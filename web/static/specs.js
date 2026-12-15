// Standalone management uses direct same-origin API requests.
(() => {
  const el = id => document.getElementById(id);
  let available = false, generation = 0, scene = null, policy = null, draft = null, revisions = [], busy = false;
  let editing = false, activeRevision = null, previewFailed = false;
  let revisionBefore = 0, revisionNext = null, revisionPrevious = [];
  let policies = [], createOperation = null;
  let initialization = null, publication = null;
  function operation(previous, ...inputs) {
    const fingerprint = JSON.stringify(inputs);
    return previous?.fingerprint === fingerprint ? previous : {fingerprint, key: crypto.randomUUID()};
  }
  const formatTime = value => new Intl.DateTimeFormat(
    document.documentElement.lang || undefined,
    {dateStyle: "medium", timeStyle: "medium"},
  ).format(new Date(value * 1000));
  const dirty = () => !!policy && editing && (!draft || el("spec-yaml").value !== draft.yaml);
  const notice = key => {
    setText(el("spec-message"), key);
    window.ConsoleUI?.notice(key);
    window.YamlEditor?.error("");
  };
  const path = suffix => "/api/v1alpha1/policies/" + encodeURIComponent(policy.id) + suffix;

  function draftView() {
    el("spec-draft-notice").hidden = editing;
    el("spec-editor-surface").hidden = !editing && !activeRevision;
    el("spec-editor-actions").hidden = !editing;
    el("spec-example").hidden = !editing;
    el("spec-yaml").readOnly = !editing;
    setText(el("spec-editor-label"), editing ? "specDraft" : "activeSpecReadOnly");
    setText(el("spec-preview-hint"), previewFailed ? "activeSpecLoadFailed" :
      policy?.activeRevisionId ? "noDraftActiveHint" : "noDraftNoActiveHint");
    setText(el("start-spec-draft"), policy?.activeRevisionId ? "editActiveSpec" : "createSpecDraft");
    el("retry-spec-preview").hidden = !previewFailed;
    el("spec-preview-retry").hidden = !previewFailed;
    el("spec-preview-warning").hidden = !editing;
    window.YamlEditor?.refresh();
  }
  function buttons() {
    el("spec-controls").disabled = busy;
    el("revisions-next").disabled = busy || revisionNext === null;
    el("revisions-previous").disabled = busy || revisionPrevious.length === 0;
    window.ConsoleUI?.setBusy(busy);
    el("save-spec").disabled = !policy || busy || !dirty();
    el("publish-spec").disabled = !policy || !editing || !draft || busy || !!dirty() || !draft.yaml.trim();
    el("start-spec-draft").disabled = !policy || busy || (!!policy.activeRevisionId && !activeRevision);
    el("retry-spec-preview").disabled = busy;
    const selected = revisions.find(item => String(item.revisionNumber) === el("revision-select").value);
    el("activate-revision").disabled = !policy || busy || !selected || selected.id === policy.activeRevisionId;
  }
  async function request(url, method = "GET", body, operationID = "") {
    const response = await fetch(url, {
      method, credentials: "omit", redirect: "error",
      headers: {"Content-Type": "application/json", "X-Guardrail-CSRF": "1", ...(operationID ? {"Idempotency-Key": operationID} : {})},
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(15000),
    });
    const data = await response.json();
    if (!response.ok) throw {status: response.status, detail: data.message};
    return data;
  }
  let navigating = false, queuedScene = null;
  function cancelNavigation() {
    queuedScene = null;
    if (!navigating) return;
    generation++;
    navigating = busy = false;
    el("scene-select").value = scene?.key || "";
    buttons();
  }
  async function action(work, navigation = false) {
    if (busy || !available) return;
    const current = generation;
    navigating = navigation;
    busy = true; buttons();
    try {
      await work(current);
    } catch (error) {
      if (current !== generation) return;
      // Keep the failed edit and its error visible instead of navigating away.
      if (navigation || queuedScene) restoreScene();
      el("scene-select").value = scene?.key || "";
      el("policy-select").value=policy?.id||"";

      notice(error.status === 409 ? "specConflict" : error.status === 422 ? "specInvalid" : "specRequestFailed");
      // Validation messages contain field guidance, never raw YAML or database errors.
      if (error.status === 422) {
        el("spec-message").removeAttribute("data-i18n");
        el("spec-message").textContent = t("specInvalid") + " " + error.detail;
        window.ConsoleUI?.notice("specInvalid", error.detail);
        window.YamlEditor?.error(t("specInvalid") + " " + error.detail);
      }
    } finally {
      if (current === generation) {
        navigating = busy = false;
        buttons();
        if (queuedScene) window.SpecUI.open(queuedScene.key, queuedScene.fromSelector);
      }
    }
  }
  function option(value, text, key) {
    const item = document.createElement("option");
    item.value = value;
    if (key) setText(item, key); else item.textContent = text;
    return item;
  }
  async function renderRevision(current = generation, loadedContent = null) {
    const revision = revisions.find(item => String(item.revisionNumber) === el("revision-select").value);
    el("revision-yaml").textContent = "";
    el("revision-meta").textContent = "";
    el("revision-meta").removeAttribute("data-i18n");
    if (!revision) { buttons(); return; }
    const policyID = policy.id;
    const isCurrent = () => current === generation && policy?.id === policyID && el("revision-select").value === String(revision.revisionNumber);
    setText(el("revision-meta"), "revisionLoading");
    try {
      const content = loadedContent?.id === revision.id ? loadedContent :
        await request("/api/v1alpha1/policy-revisions/" + encodeURIComponent(revision.id));
      if (!isCurrent()) return;
      el("revision-yaml").textContent = content.yaml;
      el("revision-meta").removeAttribute("data-i18n");
      el("revision-meta").textContent = "v" + revision.revisionNumber + " · " + formatTime(revision.publishedAt) + " · " + revision.publishedBy + " · SHA-256: " + revision.digest;
      buttons();
    } catch (error) {
      if (isCurrent()) setText(el("revision-meta"), "revisionLoadFailed");
      throw error;
    }
  }
  function revisionOptions() {
    el("revision-select").replaceChildren(...(revisions.length
      ? revisions.map(item => option(String(item.revisionNumber), "v" + item.revisionNumber))
      : [option("", "", "noRevisions")]));
  }
  async function historyPage(before, current) {
    const page = await request(path("/revisions?pageSize=20" + (before ? "&before=" + before : "")));
    if (current !== generation) return false;
    revisions = page.items; revisionBefore = before; revisionNext = page.nextBefore ?? null;
    revisionOptions();
    return true;
  }
  async function loadActiveRevision(selected) {
    const content = await request("/api/v1alpha1/policy-revisions/" + encodeURIComponent(selected.activeRevisionId));
    if (content.id !== selected.activeRevisionId || content.policyId !== selected.id || typeof content.yaml !== "string") {
      throw new Error("Active revision identity mismatch");
    }
    return content;
  }
  async function openScene(key, current, selectedPolicyID = null) {
    const base = "/api/v1alpha1/scenes/" + encodeURIComponent(key);
    const loaded = await request(base);
    if (current !== generation) return;
    const available = await request(base + "/policies");
    if (current !== generation) return;
    policies = available.filter(item => item.lifecycleState === "ACTIVE");
    const preferred = selectedPolicyID || (scene?.key === key ? policy?.id : null);
    const policyID = policies.some(item => item.id === preferred) ? preferred : loaded.defaultPolicyId;
    function selectPolicy() {
      el("policy-select").replaceChildren(...policies.map(item => option(item.id, item.name)));
      el("policy-select").value = policyID || "";
    }
    if (!policyID) {
      selectPolicy();
      scene = loaded; policy = null; draft = null; revisions = [];
      editing = false; activeRevision = null; previewFailed = false;
      el("spec-yaml").value = ""; draftView();
      revisionBefore = 0; revisionNext = null; revisionPrevious = [];
      window.ConsoleUI?.updateScene(scene);
      el("scene-select").value = scene.key;
      el("spec-editor").hidden = true;
      el("spec-active").textContent = "—";
      notice("noActiveSpec");
      return;
    }
    const policyBase = "/api/v1alpha1/policies/" + encodeURIComponent(policyID);
    const [selected, history, currentDraft] = await Promise.all([
      request(policyBase), request(policyBase + "/revisions?pageSize=20"),
      request(policyBase + "/draft").catch(error => { if (error.status === 404) return null; throw error; }),
    ]);
    if (current !== generation) return;
    let active = history.items.find(item => item.id === selected.activeRevisionId) || null;
    let activeContent = null, failedPreview = false;
    if (selected.activeRevisionId && (!currentDraft || !active)) {
      try {
        const content = await loadActiveRevision(selected);
        active = content; activeContent = content;
      } catch (error) {
        if (error.status === 401) throw error;
        failedPreview = true;
      }
    }
    if (current !== generation) return;
    selectPolicy();
    scene = loaded; policy = selected; draft = currentDraft; revisions = history.items;
    editing = !!draft; activeRevision = activeContent; previewFailed = failedPreview;
    revisionBefore = 0; revisionNext = history.nextBefore ?? null; revisionPrevious = [];
    window.ConsoleUI?.updateScene(scene);
    el("scene-select").value = scene.key;
    el("spec-yaml").value = draft?.yaml ?? activeRevision?.yaml ?? "";
    draftView();
    if (active) {
      el("spec-active").removeAttribute("data-i18n");
      el("spec-active").textContent = "v" + active.revisionNumber;
    } else setText(el("spec-active"), policy.activeRevisionId ? "activeSpecUnavailable" : "noActiveSpec");
    revisionOptions();
    try {
      await renderRevision(current, activeContent);
    } catch (error) {
      // History content is independent of the draft editor. Authentication
      // failures remain in the current view so the operator can retry.
      if (error.status === 401) throw error;
    }
    if (current !== generation) return;
    el("spec-editor").hidden = false;
  }
  async function reload(current, selected = scene?.key) {
    const list = await request("/api/v1alpha1/scenes");
    if (current !== generation) return;
    window.ConsoleUI?.setScenes(list);
    el("scene-select").replaceChildren(...(list.length
      ? list.map(item => option(item.key, item.name + " (" + item.key + ")"))
      : [option("", "", "noScenes")]));
    if (!list.length) {
      scene = null; policy = null; draft = null; revisions = [];
      policies=[];createOperation=null;el("policy-select").replaceChildren();el("spec-create-form").reset(); el("spec-editor").hidden = true; notice("noScenes"); return;
    }
    const key = list.some(item => item.key === selected) ? selected : list[0].key;
    el("scene-select").value = key;
    await openScene(key, current);
  }
  function mayDiscard() { return !dirty() || window.confirm(t("discardSpecChanges")); }
  function restoreScene() {
    el("scene-select").value = scene?.key || "";
    window.ConsoleUI?.go(scene ? "scenes/" + encodeURIComponent(scene.key) : "scenes", true);
  }

  window.SpecUI = {
    leave: cancelNavigation,
    open(key, fromSelector = false) {
      cancelNavigation();
      if (!available) return;
      // Only supersede scene reads. Let writes settle before switching editors.
      if (busy) { queuedScene = {key, fromSelector}; return; }
      if (scene?.key === key) { window.ConsoleUI?.showDetail(); return; }
      if (!mayDiscard()) { restoreScene(); return; }
      return action(async current => {
        await openScene(key, current);
        if (current === generation) {
          if (fromSelector) window.ConsoleUI?.recordScene(key);
          window.ConsoleUI?.showDetail();
          notice("specLoaded");
        }
      }, true);
    },
    setAvailable(value) {
      if (available === value) return;
      cancelNavigation();
      available = value; generation++; busy = false;
      initialization = publication = null;
      revisionBefore = 0; revisionNext = null; revisionPrevious = [];
      scene = null; policy = null; draft = null; revisions = [];
      policies=[];createOperation=null;el("policy-select").replaceChildren();el("spec-create-form").reset();
      editing = false; activeRevision = null; previewFailed = false;
      el("spec-yaml").value = ""; el("revision-yaml").textContent = ""; el("revision-meta").textContent = "";
      el("revision-meta").removeAttribute("data-i18n");
      draftView();
      el("scene-select").replaceChildren(); el("revision-select").replaceChildren();
      el("spec-editor").hidden = true; el("spec-message").textContent = "";
      el("spec-message").removeAttribute("data-i18n");
      buttons();
      if (value) void action(current => reload(current));
    },
  };
  el("scene-create-form").addEventListener("submit", event => {
    event.preventDefault();
    if (!mayDiscard()) return;
    const data = Object.fromEntries(new FormData(event.currentTarget));
    return action(async current => {
      const url = "/api/v1alpha1/scenes/" + encodeURIComponent(data.key) + ":initialize";
      const body = {name: data.name, defaultPolicyName: data.defaultPolicyName, yaml: data.yaml};
      initialization = operation(initialization, url, body);
      const created = await request(url, "POST", body, initialization.key);
      if (current !== generation) return;
      initialization = null;
      el("scene-create-form").reset();
      await reload(current, created.scene.key);
      if (current === generation) { window.ConsoleUI?.created(created.scene.key); notice("sceneCreated"); }
    });
  });
  el("policy-select").addEventListener("change", () => {
    if (!mayDiscard()) {el("policy-select").value=policy?.id||"";return;}
    const id=el("policy-select").value;
    return action(current=>openScene(scene.key,current,id));
  });
  el("spec-create-form").addEventListener("submit", event => {
    event.preventDefault(); if(!scene || !mayDiscard())return;
    const data=Object.fromEntries(new FormData(event.currentTarget));
    return action(async current=>{
      const body={name:data.name};
      createOperation = operation(createOperation, scene.key, body);
      const created=await request("/api/v1alpha1/scenes/"+encodeURIComponent(scene.key)+"/policies","POST",body,createOperation.key);
      if(current!==generation)return;
      createOperation=null;el("spec-create-form").reset();el("spec-create-panel").open=false;
      await openScene(scene.key,current,created.id);
      if(current===generation)notice("specCreated");
    });
  });
  el("scene-select").addEventListener("change", () => {
    const key = el("scene-select").value;
    return window.SpecUI.open(key, true);
  });
  el("reload-scenes").addEventListener("click", () => {
    if (mayDiscard()) return action(async current => {
      await reload(current);
      if (current === generation && scene) notice("specLoaded");
    });
  });
  el("spec-yaml").addEventListener("input", () => { buttons(); notice("specUnsaved"); });
  el("start-spec-draft").addEventListener("click", () => {
    if (!available || busy || editing || !policy || (policy.activeRevisionId && !activeRevision)) return;
    editing = true;
    el("spec-yaml").value = activeRevision?.yaml ?? "";
    draftView(); buttons(); notice("specUnsaved");
    el("spec-yaml").focus();
  });
  el("retry-spec-preview").addEventListener("click", () => action(async current => {
    if (!scene || !policy?.activeRevisionId) return;
    const selected = policy;
    try {
      const content = await loadActiveRevision(selected);
      if (current !== generation || policy?.id !== selected.id || policy.activeRevisionId !== content.id) return;
      activeRevision = content; previewFailed = false;
      if (!editing) el("spec-yaml").value = content.yaml;
      el("spec-active").removeAttribute("data-i18n");
      el("spec-active").textContent = "v" + content.revisionNumber;
      draftView();
      notice(dirty() ? "specUnsaved" : "specLoaded");
    } catch (error) {
      if (current !== generation) return;
      if (error.status === 401) throw error;
      previewFailed = true; draftView();
    }
  }));
  el("spec-example").addEventListener("click", () => {
    if (!scene || !editing || !mayDiscard()) return;
    el("spec-yaml").value = "apiVersion: guardrail.open/v1alpha1\nkind: GuardrailSpec\nmetadata:\n  name: recovery-gate\nspec:\n  description: Check whether recovery can safely continue\n  instructions: Inspect the current state and submit a verdict with evidence\n  validForSeconds: 900\n  checks:\n    - id: recovery-readiness\n      displayName: Recovery readiness\n      description: Verify that the cause of the interruption is resolved\n      instructions: Inspect current logs and metrics and provide reproducible evidence\n      criteria:\n        pass: The interruption cause is resolved and health is stable\n        block: A confirmed failure makes recovery unsafe\n        unknown: Current evidence is insufficient to decide\n      evidenceRequirements:\n        - id: recovery-evidence\n          description: Record the observation source and current health\n          appliesToVerdicts: [PASS, BLOCKED, UNKNOWN]\n";
    window.YamlEditor?.refresh();
    buttons(); notice("specUnsaved");
  });
  el("save-spec").addEventListener("click", () => action(async current => {
    if (!editing) return;
    const yaml = el("spec-yaml").value;
    if (new TextEncoder().encode(yaml).length > 65536) { notice("specTooLarge"); return; }
    const saved = await request(path("/draft"), "PUT", {yaml});
    if (current !== generation) return;
    draft = saved;
    notice("specSaved");
  }));
  el("publish-spec").addEventListener("click", () => {
    if (!editing || !draft) return;
    if (dirty()) { notice("saveSpecFirst"); return; }
    if (!window.confirm(t("confirmSpecPublish"))) return;
    return action(async current => {
      const key = scene.key, base = path(""), expected = policy.activeRevisionId;
      const body = {yaml: draft.yaml};
      publication = operation(publication, base, draft.id, body, expected);
      const attempt = publication;
      if (!attempt.revisionId) {
        const revision = await request(base + "/draft:publish", "POST", body, attempt.key);
        if (current !== generation) return;
        attempt.revisionId = revision.id;
      }
      // An activation response can be lost after the policy has already changed.
      const latest = await request(base);
      if (current !== generation) return;
      if (latest.activeRevisionId !== attempt.revisionId) {
        if (latest.activeRevisionId !== expected) return notice("specActivationConflict");
        try {
          await request(base + "/active-revision", "PUT", {
            policyRevisionId: attempt.revisionId, expectedActiveRevisionId: expected,
          });
        } catch (error) {
          if (error.status !== 409) throw error;
          if (current === generation) notice("specActivationConflict");
          return;
        }
      }
      if (current !== generation) return;
      await openScene(key, current);
      if (current === generation) { publication = null; notice("specPublished"); }
    });
  });
  el("revision-select").addEventListener("change", () => action(current => renderRevision(current)));
  el("revisions-next").addEventListener("click", () => action(async current => {
    if (revisionNext === null) return;
    const previous = revisionBefore;
    if (await historyPage(revisionNext, current)) { revisionPrevious.push(previous); await renderRevision(current); }
  }));
  el("revisions-previous").addEventListener("click", () => action(async current => {
    if (!revisionPrevious.length) return;
    if (await historyPage(revisionPrevious[revisionPrevious.length - 1], current)) { revisionPrevious.pop(); await renderRevision(current); }
  }));
  el("activate-revision").addEventListener("click", () => action(async current => {
    const revision = revisions.find(item => String(item.revisionNumber) === el("revision-select").value);
    if (!revision || !policy || revision.id === policy.activeRevisionId) return;
    const key = scene.key;
    await request(path("/active-revision"), "PUT", {policyRevisionId: revision.id, expectedActiveRevisionId: policy.activeRevisionId});
    if (current !== generation) return;
    await openScene(key, current);
    if (current === generation) notice("specPublished");
  }));
  window.addEventListener("beforeunload", event => {
    if (available && dirty()) { event.preventDefault(); event.returnValue = ""; }
  });
})();
