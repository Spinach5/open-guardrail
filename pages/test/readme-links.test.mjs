import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import test from 'node:test';
import { decodeHTMLStrict } from 'entities';
import { marked } from 'marked';

const repo = new URL('../../', import.meta.url);

function localTargets(markdown) {
  const targets = new Set();
  function add(href) {
    if (href && !/^(?:#|\/\/|[a-z][a-z0-9+.-]*:)/i.test(href)) targets.add(href);
  }
  const linkAttr = /\s(href|src|srcset)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))/gi;
  marked.walkTokens(marked.lexer(markdown), token => {
    if (token.type === 'link' || token.type === 'image') add(token.href);
    if (token.type !== 'html') return;
    // The README uses <picture> for dark/light logos and an <img> fallback.
    for (const [tag] of token.text.matchAll(/<(?:a|img|source)\b[^>]*>/gi)) {
      for (const [, name, quoted, single, bare] of tag.matchAll(linkAttr)) {
        const value = decodeHTMLStrict(quoted ?? single ?? bare).trim();
        if (name.toLowerCase() !== 'srcset') {
          add(value);
        } else {
          for (const candidate of value.split(',')) add(candidate.trim().split(/\s+/)[0]);
        }
      }
    }
  });
  return targets;
}

test('check HTML picture sources and fallback, skipping remote images and code examples', () => {
  const markdown = `<picture>
    <source srcset="dark.png 1x, dark-2x.png 2x, https://example.org/logo.png 3x">
    <img src='../light.png' srcset="//example.org/light.png" data-src="ignored.png">
  </picture>
  <a href="guide.md">Guide</a>

  \`<img src="example.png">\``;
  assert.deepEqual([...localTargets(markdown)], ['dark.png', 'dark-2x.png', '../light.png', 'guide.md']);
});

// GitHub renders these entry points directly, outside the generated site.
for (const source of ['README.md', 'docs/README.md', 'docs/i18n/README.zh-CN.md']) {
  test(`${source}: local links and images resolve in this checkout`, () => {
    const file = new URL(source, repo);
    const missing = [];
    for (const href of localTargets(readFileSync(file, 'utf8'))) {
      const target = href.startsWith('/') ? new URL(href.slice(1), repo) : new URL(href, file);
      if (!target.pathname.startsWith(repo.pathname) || !existsSync(target)) missing.push(href);
    }
    assert.deepEqual(missing, [], `${source}: missing targets: ${missing.join(', ')}`);
  });
}
