const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const vm = require("node:vm");
const source = readFileSync(join(__dirname, "static/specs.js"), "utf8");
const html = readFileSync(join(__dirname, "static/index.html"), "utf8");
const settle = () => new Promise(resolve => setImmediate(resolve));

function page() {
  function element(id = "") {
    return {id, value: "", hidden: false, disabled: false, dataset: {}, handlers: {}, textContent: "", children: [],
      addEventListener(event, fn) { this.handlers[event] = fn; },
      focus() { this.focused = true; },
      removeAttribute(name) { if (name === "data-i18n") delete this.dataset.i18n; },
      replaceChildren(...items) { this.children = items; this.value = items[0]?.value || ""; },
      reset() { this.values = {}; },
    };
  }
  const elements = new Map([...html.matchAll(/id="([^"]+)"/g)].map(m => [m[1], element(m[1])]));
  const scene = {key: "recovery", name: "Recovery", defaultPolicyId: "pol_1", runTtlSeconds: 900};
  const policy = {id: "pol_1", sceneKey: "recovery", name: "default", lifecycleState: "ACTIVE", activeRevisionId: null};
  const state = {scene, policy, draft: {id: "rev_draft", policyId: policy.id, status: "DRAFT", yaml: "saved yaml", updatedBy: "admin", updatedAt: 1}, history: [], conflict: false, pending: null};
  const calls = [];
  let ctx;
  const context = {
    document: {
      documentElement: {lang: "en"},
      getElementById(id) { assert.ok(elements.has(id), id); return elements.get(id); },
      createElement: () => element(),
    },
    window: {confirm: () => true, addEventListener() {}},
    setText(el, key) { el.textContent = key; el.dataset.i18n = key; }, t: key => key,
    message: elements.get("message"),
    FormData: class { constructor(form) { return Object.entries(form.values || {}); } },
    AbortSignal, TextEncoder, Date, crypto: {randomUUID: require("node:crypto").randomUUID},
    fetch: async (url, opts) => {
      calls.push({url, ...opts});
      if (state.pending && (!state.pendingUrl || state.pendingUrl === url)) return state.pending;
      let status = 200, data;
      if (url === "/api/v1alpha1/scenes") data = [scene];
      else if (url === "/api/v1alpha1/scenes/recovery") data = scene;
      else if (url === "/api/v1alpha1/scenes/recovery/policies" && opts.method==="GET") data = [policy,...(state.policies||[])];
      else if (url === "/api/v1alpha1/scenes/recovery/policies" && opts.method==="POST") { data={...policy,id:"pol_2",name:JSON.parse(opts.body).name,activeRevisionId:null};state.policies=[data];status=201;}
      else if (url === "/api/v1alpha1/policies/pol_2") data=state.policies[0];
      else if (url === "/api/v1alpha1/policies/pol_1") data = policy;
      else if (url.includes("/revisions?")) {
        const before = Number(url.match(/before=(\d+)/)?.[1] || 0);
        const eligible = state.history.filter(item => !before || item.revisionNumber < before);
        const items = eligible.slice(0, 20).map(({yaml, ...summary}) => summary);
        data = {items, ...(eligible.length > 20 ? {nextBefore: items.at(-1).revisionNumber} : {})};
      }
      else if (url.includes("/policy-revisions/")) {
        if (state.revisionFailure) { status = state.revisionFailureStatus || 503; data = {message: "unavailable"}; }
        else data = state.history.find(item => url.endsWith("/" + item.id));
      }
      else if (url.endsWith("/draft") && opts.method === "GET") {
        if (!state.draft) {status = 404; data = {message: "Draft not found"};} else data = state.draft;
      }
      else if (url.endsWith("/draft")) {
        if (state.conflict) { status = 409; data = {message: "conflict"}; }
        else { const input = JSON.parse(opts.body); state.draft ||= {id: "rev_draft_" + (state.history.length + 1), policyId: policy.id, status: "DRAFT", updatedBy: "admin", updatedAt: 1}; state.draft.yaml = input.yaml; data = state.draft; }
      } else if (url.endsWith("/draft:publish")) {
        if (JSON.parse(opts.body).yaml !== state.draft.yaml) { status = 409; data = {message: "draft changed"}; }
        else {
          const revision = {id: state.draft.id, policyId: policy.id, revisionNumber: state.history.length + 1, yaml: state.draft.yaml, digest: "abc", publishedAt: 1, publishedBy: "admin"};
          state.history.unshift(revision); state.draft = null; data = revision;
        }
      } else if (url.endsWith("/active-revision")) {
        policy.activeRevisionId = JSON.parse(opts.body).policyRevisionId; data = policy;
      } else data = scene;
      // Match HTTP deserialization: callers cannot mutate server-side fixtures.
      return {ok: status < 300, status, json: async () => JSON.parse(JSON.stringify(data))};
    },
  };
  ctx = vm.createContext(context);
  vm.runInContext(source, ctx);
  return {ctx, elements, state, calls};
}
// Keep the new scene load pending while the previous request settles.
function restartEditor(p) {
  p.state.pendingUrl = "/api/v1alpha1/scenes";
  p.state.pending = new Promise(() => {});
  p.ctx.window.SpecUI.init();
}

test("initialization retries reuse the key only for the same target and body", async () => {
  const p = page(); p.ctx.window.SpecUI.init(); await settle();
  const form = p.elements.get("scene-create-form"), keys = [];
  const fetch = p.ctx.fetch;
  p.ctx.fetch = async (url, opts) => {
    if (!url.endsWith(":initialize")) return fetch(url, opts);
    keys.push(opts.headers["Idempotency-Key"]);
    throw Error("response lost");
  };
  for (const [key, yaml] of [["a", "one"], ["a", "one"], ["a", "two"], ["b", "two"]]) {
    form.values = {key, name: "Example", defaultPolicyName: "default", yaml};
    await form.handlers.submit({currentTarget: form, preventDefault() {}});
  }
  assert.ok(keys[0]); assert.equal(keys[0], keys[1]);
  assert.equal(new Set(keys).size, 3);
});

test("lost publication response replays the original operation", async () => {
  const p = page(); p.ctx.window.SpecUI.init(); await settle();
  const fetch = p.ctx.fetch, keys = [];
  let accepted;
  p.ctx.fetch = async (url, opts) => {
    if (!url.endsWith("/draft:publish")) return fetch(url, opts);
    keys.push(opts.headers["Idempotency-Key"]);
    if (accepted) return accepted;
    accepted = await fetch(url, opts);
    throw Error("response lost");
  };
  const publish = p.elements.get("publish-spec").handlers.click;
  await publish(); await publish();
  assert.ok(keys[0]); assert.equal(keys[0], keys[1]);
  assert.equal(p.state.history.length, 1);
  assert.equal(p.state.policy.activeRevisionId, "rev_draft");
});

test("saving changed YAML starts a different publication operation", async () => {
  const p = page(); p.ctx.window.SpecUI.init(); await settle();
  const fetch = p.ctx.fetch, keys = [];
  p.ctx.fetch = async (url, opts) => {
    if (!url.endsWith("/draft:publish")) return fetch(url, opts);
    keys.push(opts.headers["Idempotency-Key"]);
    throw Error("timeout");
  };
  await p.elements.get("publish-spec").handlers.click();
  p.elements.get("spec-yaml").value = "new yaml";
  await p.elements.get("save-spec").handlers.click();
  await p.elements.get("publish-spec").handlers.click();
  assert.equal(new Set(keys).size, 2);
});

test("activation retry reconciles a lost response, a failed write or a concurrent edit", async () => {
  for (const mode of ["lost", "failed", "concurrent"]) {
    const p = page(); p.ctx.window.SpecUI.init(); await settle();
    const fetch = p.ctx.fetch;
    let puts = 0;
    p.ctx.fetch = async (url, opts) => {
      if (url.endsWith("/active-revision") && ++puts === 1) {
        if (mode === "lost") await fetch(url, opts);
        throw Error("connection closed");
      }
      return fetch(url, opts);
    };
    const publish = p.elements.get("publish-spec").handlers.click;
    await publish();
    if (mode === "concurrent") p.state.policy.activeRevisionId = "other";
    await publish();
    assert.equal(p.calls.filter(c => c.url.endsWith("/draft:publish")).length, 1);
    assert.equal(puts, mode === "failed" ? 2 : 1);
    assert.equal(p.state.policy.activeRevisionId, mode === "concurrent" ? "other" : "rev_draft");
    if (mode === "concurrent") assert.equal(p.elements.get("spec-message").textContent, "specActivationConflict");
  }
});

test("a conflict during activation explains how to recover the published version", async () => {
  const p = page(); p.ctx.window.SpecUI.init(); await settle();
  const fetch = p.ctx.fetch;
  p.ctx.fetch = (url, opts) => url.endsWith("/active-revision")
    ? {ok: false, status: 409, json: async () => ({message: "conflict"})}
    : fetch(url, opts);
  await p.elements.get("publish-spec").handlers.click();
  assert.equal(p.state.history.length, 1);
  assert.equal(p.state.policy.activeRevisionId, null);
  assert.equal(p.elements.get("spec-message").textContent, "specActivationConflict");
});
test("draft edits disable publication; save and publish preserve history", async () => {
  const p = page(); p.ctx.window.SpecUI.init(); await settle();
  const input = p.elements.get("spec-yaml");
  assert.equal(input.value, "saved yaml");
  input.value = "edited yaml"; input.handlers.input();
  assert.equal(p.elements.get("publish-spec").disabled, true);
  await p.elements.get("save-spec").handlers.click();
  assert.equal(p.elements.get("publish-spec").disabled, false);
  assert.equal(p.state.policy.activeRevisionId, null);
  await p.elements.get("publish-spec").handlers.click();
  assert.equal(p.elements.get("spec-active").textContent, "v1");
  assert.equal(p.elements.get("revision-yaml").textContent, "edited yaml");
  assert.equal(input.readOnly, true);
  assert.equal(input.value, "edited yaml");
  assert.equal(p.elements.get("spec-draft-notice").hidden, false);
  p.elements.get("start-spec-draft").handlers.click();
  const request = p.calls.find(c => c.url.endsWith("/active-revision"));
  assert.equal(JSON.parse(request.body).policyRevisionId, "rev_draft");
  input.value = "next edit"; input.handlers.input();
  assert.equal(p.elements.get("revision-yaml").textContent, "edited yaml");
});

function published(number, yaml = "active yaml") {
  return {id: "rev_" + number, policyId: "pol_1", status: "PUBLISHED", revisionNumber: number,
    yaml, digest: "abc", publishedAt: 1, publishedBy: "admin"};
}

test("no draft shows the actual active version read-only even outside the history page", async () => {
  const p = page();
  p.state.draft = null;
  p.state.history = Array.from({length: 25}, (_, i) => published(25 - i, "yaml-" + (25 - i)));
  p.state.policy.activeRevisionId = "rev_1";
  p.ctx.window.SpecUI.init(); await settle();
  assert.equal(p.elements.get("spec-yaml").value, "yaml-1");
  assert.equal(p.elements.get("spec-yaml").readOnly, true);
  assert.equal(p.elements.get("spec-editor-label").textContent, "activeSpecReadOnly");
  assert.equal(p.elements.get("spec-draft-notice").hidden, false);
  assert.equal(p.elements.get("spec-editor-surface").hidden, false);
  assert.equal(p.elements.get("spec-editor-actions").hidden, true);
  assert.equal(p.elements.get("spec-example").hidden, true);
  assert.equal(p.elements.get("start-spec-draft").disabled, false);
  assert.equal(p.elements.get("spec-active").textContent, "v1");
  assert.equal(p.elements.get("revision-yaml").textContent, "yaml-25");
  assert.ok(p.calls.every(c => c.method === "GET"));
  await p.elements.get("save-spec").handlers.click();
  assert.equal(p.state.draft, null);
  assert.ok(p.calls.every(c => c.method === "GET"));
});

test("editing the active version is local until an explicit save and does not activate it", async () => {
  const p = page(), revision = published(2, "# Preserve comments\nchecks: []\n");
  p.state.draft = null; p.state.history = [revision]; p.state.policy.activeRevisionId = revision.id;
  p.ctx.window.SpecUI.init(); await settle();
  p.elements.get("start-spec-draft").handlers.click();
  assert.equal(p.elements.get("spec-yaml").value, revision.yaml);
  assert.equal(p.elements.get("spec-yaml").readOnly, false);
  assert.equal(p.elements.get("spec-yaml").focused, true);
  assert.equal(p.elements.get("spec-draft-notice").hidden, true);
  assert.equal(p.elements.get("spec-editor-actions").hidden, false);
  assert.equal(p.elements.get("save-spec").disabled, false);
  assert.equal(p.elements.get("publish-spec").disabled, true);
  assert.equal(p.state.draft, null);
  assert.ok(p.calls.every(c => c.method === "GET"));
  await p.elements.get("save-spec").handlers.click();
  assert.equal(p.state.draft.yaml, revision.yaml);
  assert.equal(p.state.policy.activeRevisionId, "rev_2");
  assert.equal(p.elements.get("publish-spec").disabled, false);
  assert.equal(p.calls.filter(c => c.method === "PUT").length, 1);
  assert.equal(p.calls.some(c => c.method === "POST" || c.url.endsWith("/active-revision")), false);
});

test("an existing draft, including empty content, opens without the active preview", async () => {
  for (const yaml of ["saved custom draft", ""]) {
    const p = page(); p.state.draft.yaml = yaml;
    p.state.history = [published(1)]; p.state.policy.activeRevisionId = "rev_1";
    p.ctx.window.SpecUI.init(); await settle();
    assert.equal(p.elements.get("spec-yaml").value, yaml);
    assert.equal(p.elements.get("spec-yaml").readOnly, false);
    assert.equal(p.elements.get("spec-draft-notice").hidden, true);
    assert.equal(p.elements.get("spec-editor-actions").hidden, false);
    assert.equal(p.elements.get("save-spec").disabled, true);
    assert.equal(p.elements.get("publish-spec").disabled, yaml === "");
  }
});

test("an unavailable active version cannot block a draft or overwrite unsaved edits on retry", async () => {
  const p = page();
  p.state.history = Array.from({length: 25}, (_, i) => published(25 - i));
  p.state.policy.activeRevisionId = "rev_1";
  p.state.revisionFailure = true;
  p.ctx.window.SpecUI.init(); await settle();
  const input = p.elements.get("spec-yaml");
  assert.equal(p.elements.get("spec-editor").hidden, false);
  assert.equal(input.value, "saved yaml");
  assert.equal(input.readOnly, false);
  assert.equal(p.elements.get("spec-active").textContent, "activeSpecUnavailable");
  assert.equal(p.elements.get("spec-preview-retry").hidden, false);
  assert.equal(p.elements.get("spec-preview-warning").hidden, false);
  input.value = "unsaved local draft"; input.handlers.input();
  p.state.revisionFailure = false;
  await p.elements.get("retry-spec-preview").handlers.click();
  assert.equal(input.value, "unsaved local draft");
  assert.equal(p.state.draft.yaml, "saved yaml");
  assert.equal(p.elements.get("save-spec").disabled, false);
  assert.equal(p.elements.get("publish-spec").disabled, true);
  assert.equal(p.elements.get("spec-active").textContent, "v1");
  assert.equal(p.elements.get("spec-preview-retry").hidden, true);
  assert.ok(p.calls.every(c => c.method === "GET"));
});

test("a history content failure does not block editing an available draft", async () => {
  const p = page();
  p.state.history = [published(1)]; p.state.policy.activeRevisionId = "rev_1";
  p.state.revisionFailure = true;
  p.ctx.window.SpecUI.init(); await settle();
  assert.equal(p.elements.get("spec-editor").hidden, false);
  assert.equal(p.elements.get("spec-yaml").value, "saved yaml");
  assert.equal(p.elements.get("spec-yaml").readOnly, false);
  assert.equal(p.elements.get("revision-meta").textContent, "revisionLoadFailed");
  assert.notEqual(p.elements.get("spec-message").textContent, "specRequestFailed");
});


test("without an active version the empty state offers explicit draft creation", async () => {
  const p = page(); p.state.draft = null;
  p.ctx.window.SpecUI.init(); await settle();
  assert.equal(p.elements.get("spec-preview-hint").textContent, "noDraftNoActiveHint");
  assert.equal(p.elements.get("start-spec-draft").textContent, "createSpecDraft");
  assert.equal(p.elements.get("spec-editor-surface").hidden, true);
  p.elements.get("start-spec-draft").handlers.click();
  assert.equal(p.elements.get("spec-yaml").readOnly, false);
  assert.equal(p.elements.get("spec-editor-surface").hidden, false);
  assert.equal(p.elements.get("spec-yaml").value, "");
  assert.equal(p.state.draft, null);
});

test("a failed active read offers retry and never opens an empty copy for editing", async () => {
  const p = page(); p.state.draft = null;
  p.state.history = [published(1)]; p.state.policy.activeRevisionId = "rev_1";
  p.state.revisionFailure = true;
  p.ctx.window.SpecUI.init(); await settle();
  assert.equal(p.elements.get("spec-editor").hidden, false);
  assert.equal(p.elements.get("spec-draft-notice").hidden, false);
  assert.equal(p.elements.get("spec-preview-hint").textContent, "activeSpecLoadFailed");
  assert.equal(p.elements.get("retry-spec-preview").hidden, false);
  assert.equal(p.elements.get("start-spec-draft").disabled, true);
  p.elements.get("start-spec-draft").handlers.click();
  assert.equal(p.elements.get("spec-yaml").readOnly, true);
  assert.equal(p.elements.get("spec-editor-actions").hidden, true);
  p.state.revisionFailure = false;
  await p.elements.get("retry-spec-preview").handlers.click();
  assert.equal(p.elements.get("spec-yaml").value, "active yaml");
  assert.equal(p.elements.get("start-spec-draft").disabled, false);
  assert.equal(p.elements.get("retry-spec-preview").hidden, true);
  assert.ok(p.calls.every(c => c.method === "GET"));
});

test("an active preview arriving after the editor restarts cannot restore policy text", async () => {
  const p = page(); p.state.draft = null;
  p.state.history = [published(1, "private policy")]; p.state.policy.activeRevisionId = "rev_1";
  let resolve;
  p.state.pendingUrl = "/api/v1alpha1/policy-revisions/rev_1";
  p.state.pending = new Promise(done => {resolve = done;});
  p.ctx.window.SpecUI.init(); await settle();
  restartEditor(p);
  resolve({ok: true, status: 200, json: async () => published(1, "private policy")}); await settle();
  assert.equal(p.elements.get("spec-yaml").value, "");
  assert.equal(p.elements.get("spec-editor").hidden, true);
  assert.equal(p.elements.get("start-spec-draft").disabled, true);
});
test("a preview retry arriving after the editor restarts cannot restore a draft or version", async () => {
  const p = page();
  p.state.history = Array.from({length: 25}, (_, i) => published(25 - i));
  p.state.policy.activeRevisionId = "rev_1"; p.state.revisionFailure = true;
  p.ctx.window.SpecUI.init(); await settle();
  let resolve;
  p.state.pendingUrl = "/api/v1alpha1/policy-revisions/rev_1";
  p.state.pending = new Promise(done => {resolve = done;});
  const retry = p.elements.get("retry-spec-preview").handlers.click();
  restartEditor(p);
  resolve({ok: true, status: 200, json: async () => published(1, "private policy")});
  await retry;
  assert.equal(p.elements.get("spec-yaml").value, "");
  assert.equal(p.elements.get("spec-editor").hidden, true);
  assert.equal(p.elements.get("spec-preview-retry").hidden, true);
});
test("conflicts retain the editor content and require an explicit reload", async () => {
  const p = page(); p.ctx.window.SpecUI.init(); await settle();
  p.state.conflict = true;
  const input = p.elements.get("spec-yaml"); input.value = "my changes"; input.handlers.input();
  await p.elements.get("save-spec").handlers.click();
  assert.equal(input.value, "my changes");
  assert.equal(p.elements.get("spec-message").textContent, "specConflict");
  assert.equal(p.elements.get("spec-controls").disabled, false);
});
test("publication cannot activate a Draft replaced by another session", async () => {
  const p = page(); p.ctx.window.SpecUI.init(); await settle();
  p.state.draft.yaml = "another session's YAML";
  await p.elements.get("publish-spec").handlers.click();
  const publication = p.calls.find(c => c.url.endsWith("/draft:publish"));
  assert.equal(JSON.parse(publication.body).yaml, "saved yaml");
  assert.equal(p.elements.get("spec-message").textContent, "specConflict");
  assert.equal(p.elements.get("spec-yaml").value, "saved yaml");
  assert.equal(p.state.history.length, 0);
  assert.equal(p.calls.some(c => c.url.endsWith("/active-revision")), false);
});
test("late requests cannot restore Spec content after the editor restarts", async () => {
  const p = page();
  let resolve;
  p.state.pending = new Promise(done => {resolve = done;});
  p.ctx.window.SpecUI.init();
  restartEditor(p);
  resolve({ok: true, status: 200, json: async () => [p.state.scene]});
  await settle();
  assert.equal(p.elements.get("spec-yaml").value, "");
  assert.equal(p.elements.get("scene-select").children.length, 0);
  assert.equal(p.elements.get("spec-editor").hidden, true);
});
test("scene initialization checks the UTF-8 byte limit before sending", async () => {
  const p = page(); p.ctx.window.SpecUI.init(); await settle();
  const form = p.elements.get("scene-create-form");
  const yaml = "中".repeat(Math.floor(1024 * 1024 / 3)) + "x";
  let sent = 0;
  p.ctx.fetch = async (url, opts) => {
    if (url.endsWith(":initialize")) sent++;
    throw Error("stop after capture");
  };
  form.values = {key: "test", name: "Test", defaultPolicyName: "default", yaml: yaml + "x"};
  const submit = () => form.handlers.submit({currentTarget: form, preventDefault() {}});
  await submit();
  assert.equal(sent, 0);
  assert.equal(p.elements.get("spec-message").textContent, "specTooLarge");
  form.values.yaml = yaml;
  await submit();
  assert.equal(sent, 1);
});
test("drafts accept exactly 1 MiB and reject one extra UTF-8 byte before sending", async () => {
  const p = page(); p.ctx.window.SpecUI.init(); await settle();
  const input = p.elements.get("spec-yaml");
  const limit = 1024 * 1024;
  input.value = "中".repeat(Math.floor(limit / 3)) + "x";
  const saves = () => p.calls.filter(c => c.url.endsWith("/draft") && c.method === "PUT");
  await p.elements.get("save-spec").handlers.click();
  assert.equal(saves().length, 1);
  assert.equal(p.state.draft.yaml, input.value);
  input.value += "x";
  await p.elements.get("save-spec").handlers.click();
  assert.equal(saves().length, 1);
  assert.equal(p.elements.get("spec-message").textContent, "specTooLarge");
});
async function routedPage() {
  const p = page();
  p.ctx.URLSearchParams = URLSearchParams;
  const create = p.ctx.document.createElement;
  p.ctx.document.createElement = () => ({...create(), append() {}});
  for (const el of p.elements.values()) {
    el.setAttribute = () => {};
    el.classList = {toggle() {}};
  }
  const win = p.ctx.window;
  win.scrollTo = () => {};
  win.location = {hash: "#/scenes/recovery"};
  win.history = {replaceState(_state, _title, hash) { win.location.hash = hash; }};
  vm.runInContext(readFileSync(join(__dirname, "static/console.js"), "utf8"), p.ctx);
  const fetch = p.ctx.fetch;
  p.ctx.fetch = async (url, opts) => {
    const match = url.match(/\/scenes\/(slow|fast)(\/policies)?$/);
    if (!match) return fetch(url, opts);
    if (match[1] === "slow" && !match[2]) await p.wait;
    const data = match[2] ? [] : {key: match[1], name: match[1]};
    return {ok: true, json: async () => data};
  };
  win.ConsoleUI.init();
  win.SpecUI.init();
  p.route = path => { win.location.hash = "#/" + path; win.ConsoleUI.route(); };
  p.route("scenes/recovery");
  await settle();
  p.wait = new Promise(resolve => { p.release = resolve; });
  return p;
}
test("audit links preserve question marks and subsequent filters", async () => {
  const p = await routedPage();
  let filters;
  p.ctx.window.AuditUI = {route(params) { filters = params; }};
  p.route("audit?resourceId=report?rev=2&actorId=alice");
  assert.equal(filters.get("resourceId"), "report?rev=2");
  assert.equal(filters.get("actorId"), "alice");
});

test("leaving a pending scene does not reopen it over Runs", async () => {
  const p = await routedPage();
  p.route("scenes/slow"); p.route("runs");
  p.release(); await settle();
  assert.equal(p.elements.get("runs-view").hidden, false);
  assert.equal(p.elements.get("scenes").hidden, true);
  assert.equal(p.elements.get("scene-select").value, "recovery");
});
test("latest scene wins even when the earlier response arrives last", async () => {
  const p = await routedPage();
  p.route("scenes/slow"); p.route("scenes/fast"); await settle();
  assert.equal(p.elements.get("scene-select").value, "fast");
  p.release(); await settle();
  assert.equal(p.elements.get("scene-detail-key").textContent, "fast");
  assert.equal(p.ctx.window.location.hash, "#/scenes/fast");
});
test("declining navigation restores the hash and preserves the dirty editor", async () => {
  const p = await routedPage();
  p.elements.get("spec-yaml").value = "unsaved";
  p.ctx.window.confirm = () => false;
  p.route("scenes/fast"); await settle();
  assert.equal(p.ctx.window.location.hash, "#/scenes/recovery");
  assert.equal(p.elements.get("scene-select").value, "recovery");
  assert.equal(p.elements.get("spec-yaml").value, "unsaved");
});
test("the dropdown adds history only after confirmation and a successful load", async () => {
  const p = await routedPage(), win = p.ctx.window, entries = [];
  win.history.pushState = (_, title, hash) => { entries.push(hash); win.location.hash = hash; };
  const select = p.elements.get("scene-select");
  p.elements.get("spec-yaml").value = "changed";
  win.confirm = () => false;
  select.value = "fast"; await select.handlers.change();
  assert.deepEqual(entries, []);
  assert.equal(select.value, "recovery");
  win.confirm = () => true;
  select.value = "fast"; await select.handlers.change();
  assert.deepEqual(entries, ["#/scenes/fast"]);
});
test("a failed save cancels queued navigation without hiding the error", async () => {
  const p = await routedPage();
  p.elements.get("spec-yaml").value = "changed";
  p.state.conflict = true;
  const save = p.elements.get("save-spec").handlers.click();
  p.route("scenes/fast");
  await save; await settle();
  assert.equal(p.ctx.window.location.hash, "#/scenes/recovery");
  assert.equal(p.elements.get("spec-message").textContent, "specConflict");
  assert.equal(p.elements.get("spec-yaml").value, "changed");
});
test("navigation waits for a save and keeps only the latest destination", async () => {
  const p = await routedPage();
  p.elements.get("spec-yaml").value = "changed";
  const fetch = p.ctx.fetch;
  p.ctx.fetch = async (url, opts) => {
    if (opts.method === "PUT") await p.wait;
    return fetch(url, opts);
  };
  const save = p.elements.get("save-spec").handlers.click();
  p.route("scenes/slow"); p.route("scenes/fast");
  p.release(); await save; await settle();
  assert.equal(p.state.draft.yaml, "changed");
  assert.equal(p.elements.get("scene-detail-key").textContent, "fast");
});
test("failed scene selection keeps the selector consistent with the editor", async () => {
  const p = page(); p.ctx.window.SpecUI.init(); await settle();
  p.state.pending = Promise.resolve({ok: false, status: 503, json: async () => ({message: "unavailable"})});
  const selector = p.elements.get("scene-select");
  selector.value = "other";
  await selector.handlers.change();
  assert.equal(selector.value, "recovery");
  assert.equal(p.elements.get("spec-yaml").value, "saved yaml");
  assert.equal(p.elements.get("spec-message").textContent, "specRequestFailed");
});

test("history pages stay bounded across new publications and fetch only selected YAML", async () => {
  const p = page();
  p.state.history = Array.from({length: 45}, (_, index) => ({id: "rev_" + (45-index), policyId: "pol_1", revisionNumber: 45-index, yaml: "yaml-" + (45-index), digest: "abc", publishedAt: 1, publishedBy: "admin"}));
  p.state.policy.activeRevisionId = "rev_1"; // Active content need not be on the first page.
  p.ctx.window.SpecUI.init(); await settle();
  assert.equal(p.elements.get("revision-select").children.length,20);
  assert.equal(p.elements.get("spec-active").textContent,"v1");
  assert.equal(p.elements.get("revision-yaml").textContent,"yaml-45");
  assert.equal(p.calls.filter(c => c.url.includes("/policy-revisions/")).length,2);
  p.state.history.unshift({id:"rev_46", policyId:"pol_1", revisionNumber:46, yaml:"new", digest:"abc",publishedAt:1,publishedBy:"admin"});
  await p.elements.get("revisions-next").handlers.click();
  assert.equal(p.elements.get("revision-select").value,"25");
  assert.equal(p.elements.get("revision-select").children.length,20);
  await p.elements.get("revisions-next").handlers.click();
  assert.equal(p.elements.get("revision-select").value,"5");
  assert.equal(p.elements.get("revisions-next").disabled,true);
  await p.elements.get("revisions-previous").handlers.click();
  assert.equal(p.elements.get("revision-select").value,"25");
  assert.equal(p.elements.get("spec-yaml").value,"saved yaml");
});
test("late history detail cannot restore YAML after the editor restarts", async () => {
  const p=page();
  p.state.history=[{id:"rev_1",policyId:"pol_1",revisionNumber:1,yaml:"private yaml",digest:"abc",publishedAt:1,publishedBy:"admin"}];
  p.ctx.window.SpecUI.init();await settle();
  let resolve;
  p.state.pending=new Promise(done=>{resolve=done;});
  const selected=p.elements.get("revision-select").handlers.change();
  restartEditor(p);
  resolve({ok:true,status:200,json:async()=>p.state.history[0]});await selected;
  assert.equal(p.elements.get("revision-yaml").textContent,"");
});

test("active version on the current page reuses its summary", async () => {
  const p = page();
  p.state.history=[{id:"rev_1",policyId:"pol_1",revisionNumber:1,yaml:"yaml",digest:"abc",publishedAt:1,publishedBy:"admin"}];
  p.state.policy.activeRevisionId="rev_1";
  p.ctx.window.SpecUI.init();await settle();
  assert.equal(p.elements.get("spec-active").textContent,"v1");
  assert.equal(p.elements.get("revision-yaml").textContent,"yaml");
  assert.equal(p.calls.filter(c=>c.url.includes("/policy-revisions/")).length,1);
});
test("revision details show loading, then content or an actionable failure", async () => {
  const p=page();
  const revision={id:"rev_1",policyId:"pol_1",revisionNumber:1,yaml:"yaml",digest:"abc",publishedAt:1,publishedBy:"admin"};
  p.state.history=[revision];
  p.ctx.window.SpecUI.init();await settle();
  let resolve;
  p.state.pending=new Promise(done=>{resolve=done;});
  const success=p.elements.get("revision-select").handlers.change();
  assert.equal(p.elements.get("revision-meta").textContent,"revisionLoading");
  assert.equal(p.elements.get("revision-yaml").textContent,"");
  resolve({ok:true,status:200,json:async()=>revision});await success;
  assert.match(p.elements.get("revision-meta").textContent,/v1/);
  assert.equal(p.elements.get("revision-meta").dataset.i18n,undefined);
  p.state.pending=new Promise(done=>{resolve=done;});
  const failure=p.elements.get("revision-select").handlers.change();
  assert.equal(p.elements.get("revision-meta").textContent,"revisionLoading");
  resolve({ok:false,status:503,json:async()=>({message:"unavailable"})});await failure;
  assert.equal(p.elements.get("revision-meta").textContent,"revisionLoadFailed");
  assert.equal(p.elements.get("revision-yaml").textContent,"");
  restartEditor(p);
  assert.equal(p.elements.get("revision-meta").textContent,"");
  assert.equal(p.elements.get("revision-meta").dataset.i18n,undefined);
});

test("creating a Spec opens that Spec instead of the scene default",async()=>{
 const p=page();p.ctx.window.SpecUI.init();await settle();
 p.elements.get("spec-create-form").values={name:"Application Spec"};
 await p.elements.get("spec-create-form").handlers.submit({preventDefault(){},currentTarget:p.elements.get("spec-create-form")});
 assert.equal(p.elements.get("policy-select").value,"pol_2");
 assert.ok(p.calls.some(c=>c.url==="/api/v1alpha1/policies/pol_2"));
 assert.equal(p.elements.get("spec-message").textContent,"specCreated");
});
