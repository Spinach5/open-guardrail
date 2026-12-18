import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { chmodSync, lstatSync, mkdtempSync, mkdirSync, readFileSync, readlinkSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { release } from '../src/release.mjs';

const script = readFileSync(new URL('../src/install.sh', import.meta.url), 'utf8');

const platform = process.platform === 'darwin' ? {os:'Darwin',key:'darwin-amd64'} : {key:'linux-amd64'};
const core = ['guardrailctl', 'open-guardrail'];
const plugins = ['guardrailctl-hook', 'guardrailctl-pack', 'guardrailctl-mcp'];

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
  for (const file of [...core, ...plugins]) executable(file,'#!/bin/sh\nexit 0\n');
  function run({os='Linux',cpu='x86_64',key='linux-amd64',tag,hash}={}) {
    const version = tag ?? release.tag;
    const files = version === 'v0.1.0-alpha.1' ? core : [...core, ...plugins];
    execFileSync('tar',['-czf','package',...files], {cwd:home,env:{...process.env,COPYFILE_DISABLE:'1'}});
    hash ??= createHash('sha256').update(readFileSync(join(home,'package'))).digest('hex');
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
    for (const name of core) {
      assert.equal(readlinkSync(join(bin,name)),join(current,name));
    }
  });
}

test('upgrade, roll back only managed plugin links and reinstall', t => {
  const {run, current, bin} = fixture(t);
  const install = tag => {
    const result = run({...platform, tag});
    assert.equal(result.status, 0, result.stderr);
  };
  const alpha = 'v0.1.0-alpha.1';
  const beta = 'v0.1.0-beta.1';
  install(alpha);
  install(beta);
  const checkPlugins = () => {
    for (const name of plugins) {
      assert.equal(readlinkSync(join(bin, name)), join(current, name));
      execFileSync(join(bin, name));
    }
  };
  checkPlugins();
  assert.notEqual(run({...platform, tag:alpha, hash:'0'.repeat(64)}).status, 0);
  checkPlugins();
  install(alpha);
  for (const name of core) execFileSync(join(bin, name));
  for (const name of plugins) assert.equal(lstatSync(join(bin, name), {throwIfNoEntry:false}), undefined);
  install(beta);
  checkPlugins();

  const custom = join(bin, plugins[0]);
  rmSync(custom);
  symlinkSync('custom-hook', custom);
  install(alpha);
  assert.equal(readlinkSync(custom), 'custom-hook');
  assert.match(run({...platform, tag:beta}).stderr, /Refusing to replace/);
});

test('do not reactivate a cached installation with a non-executable CLI', t => {
  const {run, current} = fixture(t);
  const tag = 'v0.1.0-beta.1';
  assert.equal(run({...platform, tag}).status, 0);
  chmodSync(join(current, 'guardrailctl'), 0o600);
  assert.equal(run({...platform, tag:'v0.1.0-alpha.1'}).status, 0);
  const previous = readlinkSync(current);
  assert.notEqual(run({...platform, tag}).status, 0);
  assert.equal(readlinkSync(current), previous);
});

test('reinstall and switch versions, preserve active release on failure', t=>{
  const {run,current} = fixture(t);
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
