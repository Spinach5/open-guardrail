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
