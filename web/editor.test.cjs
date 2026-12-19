const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const vm = require("node:vm");

test("editor position tracks the active end of a selection", () => {
  const events = {}, position = {};
  const input = {
    value: "ab\n🎵x", selectionStart: 1, selectionEnd: 5, selectionDirection: "forward",
    addEventListener(name, handler) { events[name] = handler; }, setAttribute() {},
  };
  const elements = {"spec-yaml": input, "editor-position": position};
  const document = {
    getElementById(id) { return elements[id] ?? {replaceChildren() {}, classList: {add() {}}}; },
    createDocumentFragment() { return {append() {}}; }, createTextNode() {},
  };
  vm.runInNewContext(readFileSync(__dirname + "/static/editor.js", "utf8"), {document, window: {}});
  events.select();
  assert.equal(position.textContent, "2 : 2");
  input.selectionDirection = "backward";
  events.select();
  assert.equal(position.textContent, "1 : 2");
});

test("explicit indentation keeps block scalar content out of key highlighting", () => {
  for (const marker of ["|2", ">-2", "|2+"]) {
    const keys = [];
    const input = {value: `message: ${marker}\n  example: text\nnext: value`, addEventListener() {}, setAttribute() {}};
    const document = {
      getElementById(id) { return id === "spec-yaml" ? input : {replaceChildren() {}, classList: {add() {}}}; },
      createElement() { return {}; }, createTextNode() {},
      createDocumentFragment() { return {append(...nodes) {
        for (const node of nodes) if (node?.className === "yaml-key") keys.push(node.textContent);
      }}; },
    };
    vm.runInNewContext(readFileSync(__dirname + "/static/editor.js", "utf8"), {document, window: {}});
    assert.deepEqual(keys, ["message", "next"], marker);
  }
});
