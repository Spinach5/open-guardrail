import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdtempSync, mkdirSync, readFileSync, readlinkSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { release } from '../src/release.mjs';

const script = readFileSync(new URL('../src/install.sh', import.meta.url), 'utf8');

// Run the actual piped script against local assets, without network or a real user profile.
function fixture(t) {
  const home = mkdtempSync(join(tmpdir(), 'install test-'));
  t.after(() => rmSync(home, {recursive:true, force:true}));
  const bin = join(home, '.local/bin');
  const current = join(home, '.local/share/open-guardrail/current');
  const executable = (name,text) => writeFileSync(join(home,name),text,{mode:0o755});
  executable('uname', '#!/bin/sh\nif [ "$1" = -s ]; then echo "$OS"; else echo "$CPU"; fi\n');
  executable('curl', `#!/bin/sh
set -eu
while [ "$1" != -o ]; do shift; done
case "$3" in
  "$BASE/SHA256SUMS") cp "$HOME/sums" "$2" ;;
  "$BASE/$ARCHIVE") cp "$HOME/package" "$2" ;;
  *) exit 1 ;;
esac
`);
  const files = ['guardrailctl','open-guardrail','guardrailctl-pack'];
  for (const file of files) executable(file,'#!/bin/sh\nexit 0\n');
  execFileSync('tar',['-czf','package',...files], {cwd:home,env:{...process.env,COPYFILE_DISABLE:'1'}});
  const sha = createHash('sha256').update(readFileSync(join(home,'package'))).digest('hex');
  function run({os='Linux',cpu='x86_64',key='linux-amd64',tag,hash=sha}={}) {
    const version = tag ?? release.tag;
    const archive = `open-guardrail-${version.slice(1)}-${key}.tar.gz`;
    writeFileSync(join(home,'sums'),`${hash}  ${archive}\n`);
    return spawnSync('sh',['-s','--',...(tag ? [tag] : [])],{
      input:script,encoding:'utf8',cwd:home,
      env:{HOME:home,PATH:`${home}:${process.env.PATH}`,OS:os,CPU:cpu,ARCHIVE:archive,
        BASE:`https://github.com/alibaba/open-guardrail/releases/download/${version}`},
    });
  }
  return {run,current,bin,executable};
}

for (const [os,cpu,key] of [
  ['Darwin','arm64','darwin-arm64'], ['Darwin','x86_64','darwin-amd64'],
  ['Linux','aarch64','linux-arm64'], ['Linux','x86_64','linux-amd64'],
]) {
  test(`installer uses the published tag for ${key}`,t=>{
    const {run,current,bin} = fixture(t);
    const result = run({os,cpu,key});
    assert.equal(result.status,0,result.stderr);
    assert.equal(readlinkSync(current),`${release.tag}-${key}`);
    for (const name of ['open-guardrail','guardrailctl','guardrailctl-pack']) {
      assert.equal(readlinkSync(join(bin,name)),join(current,name));
    }
  });
}

test('reinstall and switch versions, preserve active release on failure', t=>{
  const {run,current} = fixture(t);
  const platform = process.platform === 'darwin' ? {os:'Darwin',key:'darwin-amd64'} : {key:'linux-amd64'};
  for (const tag of [undefined,undefined,'v1.2.3-beta.1','v1.2.3-rc.1','v1.2.3']) {
    const result = run({...platform,tag});
    assert.equal(result.status,0,result.stderr);
    assert.equal(readlinkSync(current),`${tag ?? release.tag}-${platform.key}`);
  }
  assert.match(run({hash:'0'.repeat(64)}).stderr,/SHA-256 mismatch/);
  assert.match(run({tag:'../invalid'}).stderr,/Invalid release tag/);
  assert.match(run({tag:'v1.2.3-rc.x'}).stderr,/Invalid release tag/);
  assert.match(run({cpu:'unsupported'}).stderr,/Supported processors/);
  assert.equal(readlinkSync(current),`v1.2.3-${platform.key}`);
});

for (const [os,key] of [['Linux','linux-amd64'],['Darwin','darwin-amd64']]) {
  test(`switch versions on ${os} when mv lacks -T and -h`, t=>{
    const {run,current,executable} = fixture(t);
    executable('mv','#!/bin/sh\ncase "$1" in -*T*|-*h*) exit 1 ;; esac\nexec /bin/mv "$@"\n');
    assert.equal(run({os,key}).status,0);
    assert.equal(run({os,key,tag:'v1.2.3-rc.1'}).status,0);
    assert.equal(readlinkSync(current),`v1.2.3-rc.1-${key}`);
  });
}

test('report a stale lock without breaking it', t=>{
  const {run,current} = fixture(t);
  assert.equal(run().status,0);
  mkdirSync(join(current,'..','.lock'));
  assert.match(run().stderr,/rmdir ".*\.lock"/);
  assert.equal(readlinkSync(current),`${release.tag}-linux-amd64`);
});

test('missing tools are identified before a download',()=>{
  const result = spawnSync('/bin/sh',[],{input:script,encoding:'utf8',env:{PATH:'/missing'}});
  assert.notEqual(result.status,0);
  assert.match(result.stderr,/Missing required command: uname/);
});

test('conflicting commands are never overwritten',t=>{
  const {run,bin} = fixture(t);
  mkdirSync(bin,{recursive:true});
  const file = join(bin,'guardrailctl');
  writeFileSync(file,'existing');
  assert.match(run().stderr,/Refusing to replace/);
  assert.equal(readFileSync(file,'utf8'),'existing');
  assert.throws(()=>readlinkSync(join(bin,'open-guardrail')),{code:'ENOENT'});
});
