const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

function extractBoardLiveRefreshScript() {
  return fs.readFileSync(path.join(__dirname, "board_assets", "board_live.js"), "utf8");
}

function extractBoardSearchScript() {
  return fs.readFileSync(path.join(__dirname, "board_assets", "board_search.js"), "utf8");
}

class FakeElement {
  constructor(tagName, attrs = {}) {
    this.tagName = tagName.toUpperCase();
    this.attributes = { ...attrs };
    this.children = [];
    this.parentNode = null;
    this.style = {};
    this.hidden = false;
    this.open = false;
    this.textContent = "";
    this.id = attrs.id || "";
    this._innerHTML = "";
    this.listeners = {};
    this.isFocused = false;
    this.dataset = {};
    this.ownerDocument = null;
    this.value = attrs.value || "";
    this.selectionStart = this.value.length;
    this.selectionEnd = this.value.length;
    this.selectionDirection = "none";
  }

  setAttribute(name, value) {
    this.attributes[name] = String(value);
    if (name === "id") {
      this.id = String(value);
    }
    if (name === "data-board-main") {
      this.dataset["board-main"] = String(value);
    }
  }

  getAttribute(name) {
    return this.attributes[name] ?? null;
  }

  get childNodes() {
    return this.children;
  }

  appendChild(child) {
    child.parentNode = this;
    child.ownerDocument = this.ownerDocument;
    this.children.push(child);
  }

  replaceChild(child, ref) {
    child.parentNode = this;
    child.ownerDocument = this.ownerDocument;
    const index = this.children.indexOf(ref);
    if (index >= 0) {
      this.children[index] = child;
    } else {
      this.children.push(child);
    }
    if (ref && ref.parentNode === this) {
      ref.parentNode = null;
    }
  }

  replaceChildren(...children) {
    for (const child of this.children) {
      if (child && child.parentNode === this) child.parentNode = null;
    }
    this.children = [];
    for (const child of children) {
      if (!child) continue;
      child.parentNode = this;
      child.ownerDocument = this.ownerDocument;
      this.children.push(child);
    }
  }

  insertBefore(child, ref) {
    child.parentNode = this;
    child.ownerDocument = this.ownerDocument;
    const index = this.children.indexOf(ref);
    if (index >= 0) {
      this.children.splice(index, 0, child);
    } else {
      this.children.push(child);
    }
  }

  focus() {
    this.isFocused = true;
    if (this.ownerDocument) {
      this.ownerDocument.activeElement = this;
    }
  }

  setSelectionRange(start, end, direction) {
    this.selectionStart = start;
    this.selectionEnd = end;
    this.selectionDirection = direction || "none";
  }

  addEventListener(event, handler) {
    this.listeners[event] ||= [];
    this.listeners[event].push(handler);
  }

  dispatchEvent(event) {
    for (const handler of this.listeners[event] || []) {
      handler();
    }
  }

  querySelector(selector) {
    if (selector === "main[data-board-main]") {
      return this.findDescendant((child) => child.tagName === "MAIN" && child.getAttribute("data-board-main") !== null);
    }
    if (selector === "[data-board-search-section]") {
      return this.findDescendant((child) => child.getAttribute("data-board-search-section") !== null);
    }
    if (selector === "form[data-board-search-form]") {
      return this.findDescendant((child) => child.tagName === "FORM" && child.getAttribute("data-board-search-form") !== null);
    }
    if (selector === "input[name=search]") {
      return this.findDescendant((child) => child.tagName === "INPUT" && child.getAttribute("name") === "search");
    }
    if (selector === "select[name=entity_type]") {
      return this.findDescendant((child) => child.tagName === "SELECT" && child.getAttribute("name") === "entity_type");
    }
    if (selector === "button[type=submit]") {
      return this.findDescendant((child) => child.tagName === "BUTTON" && child.getAttribute("type") === "submit");
    }
    if (selector === "[data-board-search-results]") {
      return this.findDescendant((child) => child.getAttribute("data-board-search-results") !== null);
    }
    if (selector === "[data-board-search-status]") {
      return this.findDescendant((child) => child.getAttribute("data-board-search-status") !== null);
    }
    if (selector === "[data-board-search-result]") {
      return this.findDescendant((child) => child.getAttribute("data-board-search-result") !== null);
    }
    if (selector === "button[data-board-search-load-more]") {
      return this.findDescendant((child) => child.tagName === "BUTTON" && child.getAttribute("data-board-search-load-more") !== null);
    }
    if (selector === "details[id]") {
      return this.findDescendant((child) => child.tagName === "DETAILS" && child.id !== "");
    }
    if (selector.startsWith("#")) {
      const id = selector.slice(1);
      return this.findDescendant((child) => child.id === id);
    }
    return null;
  }

  querySelectorAll(selector) {
    const results = [];
    if (selector === "details[id]") {
      this.walk((child) => {
        if (child.tagName === "DETAILS" && child.id !== "") {
          results.push(child);
        }
      });
      return results;
    }
    if (selector === "option") {
      this.walk((child) => {
        if (child.tagName === "OPTION") results.push(child);
      });
      return results;
    }
    if (selector === "[data-board-search-result]" || selector === "button[data-board-search-load-more]" || selector === "button[type=submit]" || selector === "button") {
      this.walk((child) => {
        if (selector === "[data-board-search-result]" && child.getAttribute("data-board-search-result") !== null) results.push(child);
        if (selector === "button[data-board-search-load-more]" && child.tagName === "BUTTON" && child.getAttribute("data-board-search-load-more") !== null) results.push(child);
        if (selector === "button[type=submit]" && child.tagName === "BUTTON" && child.getAttribute("type") === "submit") results.push(child);
        if (selector === "button" && child.tagName === "BUTTON") results.push(child);
      });
      return results;
    }
    return results;
  }

  contains(node) {
    if (this === node) return true;
    let found = false;
    this.walk((child) => {
      if (child === node) found = true;
    });
    return found;
  }

  findDescendant(predicate) {
    let match = null;
    this.walk((child) => {
      if (!match && predicate(child)) {
        match = child;
      }
    });
    return match;
  }

  walk(visitor) {
    for (const child of this.children) {
      visitor(child);
      child.walk(visitor);
    }
  }

  get innerHTML() {
    return this._innerHTML;
  }

  set innerHTML(value) {
    this._innerHTML = value;
    this.children = [];
    if (!value) {
      return;
    }
    const stack = [this];
    const tagRegex = /<\/?([a-zA-Z0-9-]+)([^>]*)>/g;
    let match;
    while ((match = tagRegex.exec(value)) !== null) {
      const full = match[0];
      const tagName = match[1].toLowerCase();
      const attrsText = match[2] || "";
      const isClosing = full.startsWith("</");
      if (isClosing) {
        if (stack.length > 1) {
          stack.pop();
        }
        continue;
      }
      const attrs = {};
      const attrRegex = /([a-zA-Z0-9:-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g;
      let attrMatch;
      while ((attrMatch = attrRegex.exec(attrsText)) !== null) {
        const name = attrMatch[1];
        const rawAttr = attrMatch[2] ?? attrMatch[3] ?? attrMatch[4] ?? "";
        const attrValue = rawAttr.replace(/&#34;|&quot;/g, '"').replace(/&amp;/g, "&");
        attrs[name] = attrValue === "" ? true : attrValue;
      }
      const element = new FakeElement(tagName, attrs);
      element.ownerDocument = this.ownerDocument;
      if (attrs.open !== undefined) {
        element.open = true;
      }
      const parent = stack[stack.length - 1];
      parent.appendChild(element);
      if (!full.endsWith("/>") && tagName !== "input" && tagName !== "img" && tagName !== "meta" && tagName !== "link" && tagName !== "hr" && tagName !== "br") {
        stack.push(element);
      }
    }
  }
}

class FakeHistory {
  constructor(location, windowListeners) {
    this.state = null;
    this.entries = [];
    this.index = -1;
    this.location = location;
    this.windowListeners = windowListeners;
  }
  pushState(state, _, url) {
    this.state = state;
    this.entries.push({ url, state });
    this.index = this.entries.length - 1;
    this.updateLocation(url);
  }
  replaceState(state, _, url) {
    this.state = state;
    if (this.entries.length === 0) this.entries.push({ url, state });
    else this.entries[this.index] = { url, state };
    this.updateLocation(url);
  }
  updateLocation(url) {
    const question = url.indexOf("?");
    this.location.search = question >= 0 ? url.slice(question) : "";
    this.location.href = "http://example.test" + url;
  }
  back() {
    if (this.index > 0) {
      this.index -= 1;
      const entry = this.entries[this.index];
      this.updateLocation(entry.url);
      for (const handler of this.windowListeners.popstate || []) handler({});
    }
  }
}

class FakeDOMParser {
  parseFromString(body) {
    const document = new FakeElement("document");
    const main = new FakeElement("main", { id: "parsed-main", "data-board-main": "" });
    main.ownerDocument = document;
    main.innerHTML = body;
    const nestedMain = main.children.find((child) => child.tagName === "MAIN" && child.getAttribute("data-board-main") !== null);
    const resultMain = nestedMain || main;
    document.querySelector = (selector) => {
      if (selector === "main[data-board-main]") {
        return resultMain;
      }
      return null;
    };
    document.querySelectorAll = (selector) => {
      if (selector === "details[id]") {
        return resultMain.querySelectorAll(selector);
      }
      return [];
    };
    return document;
  }
}

function createHarness({ initialTestHooks = null, randomValue = 0.2, boardResponses = [], pageResponses = [] } = {}) {
  const timers = new Map();
  let nextTimerId = 1;
  let now = 1_700_000_000_000;
  const fetchCalls = [];
  const timerDelays = [];

  const document = new FakeElement("document");
  document.visibilityState = "visible";
  document.activeElement = null;
  document.listeners = {};
  document.addEventListener = (event, handler) => {
    document.listeners[event] ||= [];
    document.listeners[event].push(handler);
  };
  document.createElement = (tagName) => {
    const element = new FakeElement(tagName);
    element.ownerDocument = document;
    return element;
  };
  document.ownerDocument = document;

  const location = { href: "http://example.test/search", search: "" };
  const windowListeners = {};
  const window = {
    location,
    history: null,
    scrollY: 0,
    scrollTo: (x, y) => {
      window.scrollY = y;
    },
    addEventListener: () => {},
    __rhizomeBoardLiveClient: undefined,
    __rhizomeBoardLiveTestHooks: initialTestHooks,
  };
  window.history = new FakeHistory(location, windowListeners);
  window.listeners = windowListeners;
  window.addEventListener = (event, handler) => {
    window.listeners[event] ||= [];
    window.listeners[event].push(handler);
  };

  const setTimeoutImpl = (fn, delay) => {
    const id = nextTimerId++;
    const deadline = now + delay;
    timers.set(id, { id, deadline, fn, active: true });
    timerDelays.push(delay);
    return id;
  };
  const clearTimeoutImpl = (id) => {
    const timer = timers.get(id);
    if (timer) {
      timer.active = false;
      timers.delete(id);
    }
  };

  const fetchImpl = async (url, options = {}) => {
    const requestUrl = typeof url === "string" ? url : url.url;
    fetchCalls.push({ url: requestUrl, options });
    const response = requestUrl === "/api/board"
      ? (boardResponses.shift() || { status: 200, ok: true, headers: { get: () => '"ETAG-1"' }, text: "<main data-board-main></main>" })
      : (pageResponses.shift() || { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-1"' : null }, text: "<main data-board-main></main>" });
    const headers = response.headers ?? (requestUrl === "/api/board"
      ? { get: () => '"ETAG-1"' }
      : { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-NEW"' : null });
    return {
      status: response.status ?? 200,
      ok: response.ok ?? true,
      headers,
      text: async () => response.text ?? "",
    };
  };

  const randomImpl = () => randomValue;
  const nowImpl = () => new Date(now);

  const context = {
    window,
    document,
    DOMParser: FakeDOMParser,
    fetch: fetchImpl,
    URLSearchParams,
    URL,
    AbortController: class AbortController {
      constructor() {
        this.signal = { aborted: false };
      }
      abort() {
        this.signal.aborted = true;
      }
    },
    setTimeout: setTimeoutImpl,
    clearTimeout: clearTimeoutImpl,
    Math,
    Date,
    console,
    globalThis: null,
  };
  context.globalThis = context;

  return {
    context,
    document,
    window,
    fetchCalls,
    timers,
    timerDelays,
    fetchImpl,
    setTimeoutImpl,
    clearTimeoutImpl,
    get now() {
      return now;
    },
    set now(value) {
      now = value;
    },
    nowImpl,
    randomImpl,
  };
}

function loadClient(scriptSource, harness) {
  const context = vm.createContext(harness.context);
  vm.runInContext(scriptSource, context, { filename: "board_html.go" });
  return context.window.__rhizomeBoardLiveTestHooks?.BoardLiveClient;
}

test("304 responses clear stale state and use the normal interval", async () => {
  const harness = createHarness({ initialTestHooks: {}, pageResponses: [
    { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-1"' : null }, text: '<main data-board-main data-board-etag="&#34;ETAG-1&#34;"></main>' },
    { status: 304, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-1"' : null } },
  ] });
  const scriptSource = extractBoardLiveRefreshScript();
  const root = new FakeElement("main", { id: "root-main", "data-board-main": "" });
  root.ownerDocument = harness.document;
  const initialChild = new FakeElement("div", { id: "initial" });
  root.appendChild(initialChild);
  harness.document.children = [root];
  harness.document.querySelector = (selector) => {
    if (selector === "main[data-board-main]") {
      return root;
    }
    return null;
  };
  harness.document.querySelectorAll = () => [];
  const Client = loadClient(scriptSource, harness);
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });

  await client.refresh(false);
  await client.refresh(false);

  const pageFetches = harness.fetchCalls.filter(({ url }) => url === "/");
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(pageFetches[1].options.headers["If-None-Match"], '"ETAG-1"');
  assert.equal(client.staleStatus, null);
  assert.ok(client.lastSuccessfulRefreshAt);
  assert.equal(harness.timerDelays[harness.timerDelays.length - 1], 15000);
});

test("changed responses reconcile content and restore details, focus, and scroll", async () => {
  const harness = createHarness({ initialTestHooks: {}, pageResponses: [{ status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-1"' : null }, text: '<main data-board-main data-board-etag="&#34;ETAG-1&#34;"><details id="open-one" open></details><input id="focused" /></main>' }] });
  const scriptSource = extractBoardLiveRefreshScript();
  const root = new FakeElement("main", { id: "root-main", "data-board-main": "" });
  root.ownerDocument = harness.document;
  const existingDetail = new FakeElement("details", { id: "open-one" });
  existingDetail.open = true;
  root.appendChild(existingDetail);
  const focusTarget = new FakeElement("input", { id: "focused" });
  focusTarget.ownerDocument = harness.document;
  root.appendChild(focusTarget);
  harness.document.children = [root];
  harness.document.querySelector = (selector) => {
    if (selector === "main[data-board-main]") {
      return root;
    }
    return null;
  };
  harness.document.querySelectorAll = () => [];
  harness.document.activeElement = focusTarget;
  harness.window.scrollY = 124;
  const Client = loadClient(scriptSource, harness);
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: class {
      parseFromString(body) {
        const doc = new FakeElement("document");
        const main = new FakeElement("main", { id: "parsed-main", "data-board-main": "" });
        main.ownerDocument = doc;
        main.innerHTML = body;
        doc.querySelector = (selector) => {
          if (selector === "main[data-board-main]") {
            return main;
          }
          return null;
        };
        doc.querySelectorAll = () => [];
        return doc;
      }
    },
  });
  await client.refresh(false);

  assert.equal(root.querySelector("#focused")?.id, "focused");
  assert.equal(root.querySelectorAll("details[id]").length, 1);
  assert.equal(root.querySelectorAll("details[id]")[0].open, true);
  assert.equal(harness.document.activeElement?.id, "focused");
  assert.equal(harness.window.scrollY, 124);
  assert.ok(client.lastSuccessfulRefreshAt);
});

test("SSE refresh retries header or embedded validator mismatch without another event", async () => {
  FakeEventSource.instances = [];
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [
      { status: 200, ok: true, headers: { get: (name) => name === "ETag" ? '"etag-a"' : (name === "X-Board-ETag" ? '"etag-b"' : null) }, text: '<main data-board-main data-board-etag="&#34;etag-a&#34;"><div id="snapshot-bad-header"></div></main>' },
      { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"etag-a"' : null }, text: '<main data-board-main data-board-etag="&#34;etag-b&#34;"><div id="snapshot-bad-body"></div></main>' },
      { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"etag-a"' : null }, text: '<main data-board-main data-board-etag="&#34;etag-a&#34;"><div id="snapshot-a"></div></main>' },
    ],
  });
  const root = new FakeElement("main", { id: "root-main", "data-board-main": "", "data-board-etag": '"etag-old"' });
  root.ownerDocument = harness.document;
  const oldChild = new FakeElement("div", { id: "snapshot-old" });
  root.appendChild(oldChild);
  const Client = loadClient(extractBoardLiveRefreshScript(), harness);
  harness.document.children = [root];
  harness.document.querySelector = (selector) => (selector === "main[data-board-main]" ? root : null);
  harness.document.querySelectorAll = () => [];
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
    EventSource: FakeEventSource,
  });

  const es = FakeEventSource.instances[0];
  es.readyState = 1;
  es.dispatch("ready", { data: JSON.stringify({ watermark: "a" }) });
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/")[0].options.headers["If-None-Match"], '"etag-old"');
  assert.equal(root.children[0].id, "snapshot-old");
  assert.equal(client.etag, '"etag-old"');
  assert.equal(client.staleStatus, "stale");
  assert.equal(harness.timers.size, 1);
  es.dispatch("ready", { data: JSON.stringify({ watermark: "a" }) });
  assert.equal(harness.timers.size, 1);

  const scheduled = Array.from(harness.timers.values())[0];
  harness.timers.delete(scheduled.id);
  scheduled.fn();
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/")[1].options.headers["If-None-Match"], '"etag-old"');
  assert.equal(root.children[0].id, "snapshot-old");
  assert.equal(client.staleStatus, "stale");
  assert.equal(harness.timers.size, 1);
  const retry = Array.from(harness.timers.values())[0];
  assert.ok(retry.deadline > scheduled.deadline);
  harness.timers.delete(retry.id);
  retry.fn();
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/")[2].options.headers["If-None-Match"], '"etag-old"');
  assert.equal(root.children[0].id, "snapshot-a");
  assert.equal(client.etag, '"etag-a"');
  assert.equal(client.staleStatus, null);
  assert.equal(harness.timers.size, 0);
  client.stop();
});

test("unexpected or mismatched 304 validator retains content and schedules a retry", async () => {
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [
      { status: 304, ok: true, headers: { get: () => null } },
      { status: 304, ok: true, headers: { get: (name) => name === "ETag" ? '"etag-other"' : null } },
    ],
  });
  const Client = loadClient(extractBoardLiveRefreshScript(), harness);
  const root = createTestRoot(harness);
  const initialChild = new FakeElement("div", { id: "initial" });
  root.appendChild(initialChild);
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
    etag: "",
  });
  await client.refresh(false);
  assert.equal(client.etag, "");
  assert.equal(root.children[0], initialChild);
  assert.equal(client.staleStatus, "stale");

  client.etag = '"etag-old"';
  client.clearStale();
  await client.refresh(false);
  assert.equal(client.etag, '"etag-old"');
  assert.equal(root.children[0], initialChild);
  assert.equal(client.staleStatus, "stale");
  client.stop();
});

test("missing validator retains content and schedules a retry", async () => {
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [{ status: 200, ok: true, headers: { get: () => null }, text: "<main data-board-main></main>" }],
  });
  const Client = loadClient(extractBoardLiveRefreshScript(), harness);
  const root = createTestRoot(harness);
  const initialChild = new FakeElement("div", { id: "initial" });
  root.appendChild(initialChild);
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
    etag: '"etag-old"',
  });
  await client.refresh(false);
  assert.equal(client.etag, '"etag-old"');
  assert.equal(root.children[0], initialChild);
  assert.equal(client.staleStatus, "stale");
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 1);
  assert.equal(harness.timers.size, 1);
  client.stop();
});

test("failed responses keep the old content, mark stale, and retry with jittered backoff", async () => {
  const harness = createHarness({ initialTestHooks: {}, randomValue: 0.2, pageResponses: [{ status: 500, ok: false, headers: { get: () => '"ETAG-1"' } }] });
  const scriptSource = extractBoardLiveRefreshScript();
  const root = new FakeElement("main", { id: "root-main", "data-board-main": "" });
  root.ownerDocument = harness.document;
  const existingChild = new FakeElement("div", { id: "keep-me" });
  root.appendChild(existingChild);
  harness.document.children = [root];
  harness.document.querySelector = (selector) => {
    if (selector === "main[data-board-main]") {
      return root;
    }
    return null;
  };
  harness.document.querySelectorAll = () => [];
  const Client = loadClient(scriptSource, harness);
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });
  await client.refresh(false);

  assert.equal(root.querySelector("#keep-me")?.id, "keep-me");
  assert.equal(client.staleStatus, "stale");
  assert.equal(harness.timerDelays[harness.timerDelays.length - 1], 1700);
});

test("missing page validator preserves the old validator and marks stale", async () => {
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [{ status: 200, ok: true, headers: { get: () => null }, text: "<main data-board-main><div id=\"must-not-replace\"></div></main>" }],
  });
  const root = new FakeElement("main", { id: "root-main", "data-board-main": "" });
  root.ownerDocument = harness.document;
  const oldChild = new FakeElement("div", { id: "keep-old" });
  root.appendChild(oldChild);
  harness.document.children = [root];
  harness.document.querySelector = (selector) => (selector === "main[data-board-main]" ? root : null);
  harness.document.querySelectorAll = () => [];
  const Client = loadClient(extractBoardLiveRefreshScript(), harness);
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
    etag: '"etag-old"',
  });

  await client.refresh(false);
  assert.equal(client.etag, '"etag-old"');
  assert.equal(root.children[0].id, "keep-old");
  assert.equal(client.staleStatus, "stale");
  assert.ok(harness.timerDelays[harness.timerDelays.length - 1] >= 1700);
});

test("malformed page validator is rejected", () => {
  const harness = createHarness({ initialTestHooks: {} });
  const Client = loadClient(extractBoardLiveRefreshScript(), harness);
  const client = new Client(createTestRoot(harness), {
    EventSource: null,
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });
  assert.equal(client.isUsableBoardETag("unquoted"), false);
  assert.equal(client.isUsableBoardETag('"quoted"'), true);
  client.close();
});

test("missing board main preserves the old validator and marks stale", async () => {
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [{ status: 200, ok: true, headers: { get: (name) => name === "X-Board-ETag" ? '"etag-new"' : null }, text: "<div>invalid board page</div>" }],
  });
  const root = new FakeElement("main", { id: "root-main", "data-board-main": "" });
  root.ownerDocument = harness.document;
  const oldChild = new FakeElement("div", { id: "keep-old" });
  root.appendChild(oldChild);
  harness.document.children = [root];
  harness.document.querySelector = (selector) => (selector === "main[data-board-main]" ? root : null);
  harness.document.querySelectorAll = () => [];
  const Client = loadClient(extractBoardLiveRefreshScript(), harness);
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: class {
      parseFromString() {
        return new FakeElement("document");
      }
    },
    etag: '"etag-old"',
  });

  await client.refresh(false);
  assert.equal(client.etag, '"etag-old"');
  assert.equal(root.children[0].id, "keep-old");
  assert.equal(client.staleStatus, "stale");
  assert.ok(harness.timerDelays[harness.timerDelays.length - 1] >= 1700);
});

test("default window timers are bound to window", () => {
  const harness = createHarness({ initialTestHooks: {} });
  const scriptSource = extractBoardLiveRefreshScript();
  const root = new FakeElement("main", { id: "root-main", "data-board-main": "" });
  root.ownerDocument = harness.document;
  harness.document.children = [root];
  harness.document.querySelector = (selector) => {
    if (selector === "main[data-board-main]") {
      return root;
    }
    return null;
  };
  harness.document.querySelectorAll = () => [];

  let scheduled = false;
  harness.window.setTimeout = function (fn, delay) {
    if (this !== harness.window) {
      throw new TypeError("Illegal invocation");
    }
    scheduled = true;
    return harness.setTimeoutImpl(fn, delay);
  };
  harness.window.clearTimeout = function (id) {
    if (this !== harness.window) {
      throw new TypeError("Illegal invocation");
    }
    return harness.clearTimeoutImpl(id);
  };

  const Client = loadClient(scriptSource, harness);
  new Client(root, {
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });

  assert.equal(scheduled, true);
});

test("a later success clears stale state and restores the normal interval", async () => {
  const harness = createHarness({ initialTestHooks: {}, randomValue: 0.2, pageResponses: [
    { status: 500, ok: false, headers: { get: () => '"ETAG-1"' } },
    { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-1"' : null }, text: "<main data-board-main></main>" },
  ] });
  const scriptSource = extractBoardLiveRefreshScript();
  const root = new FakeElement("main", { id: "root-main", "data-board-main": "" });
  root.ownerDocument = harness.document;
  harness.document.children = [root];
  harness.document.querySelector = (selector) => {
    if (selector === "main[data-board-main]") {
      return root;
    }
    return null;
  };
  harness.document.querySelectorAll = () => [];
  const Client = loadClient(scriptSource, harness);
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });
  await client.refresh(false);
  await client.refresh(false);

  assert.equal(client.staleStatus, null);
  assert.equal(harness.timerDelays[harness.timerDelays.length - 1], 15000);
});

test("visibility changes stop and restart the refresh loop", async () => {
  const harness = createHarness({ initialTestHooks: {}, pageResponses: [{ status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-1"' : null }, text: "<main data-board-main></main>" }] });
  const scriptSource = extractBoardLiveRefreshScript();
  const root = new FakeElement("main", { id: "root-main", "data-board-main": "" });
  root.ownerDocument = harness.document;
  harness.document.children = [root];
  harness.document.querySelector = (selector) => {
    if (selector === "main[data-board-main]") {
      return root;
    }
    return null;
  };
  harness.document.querySelectorAll = () => [];
  const Client = loadClient(scriptSource, harness);
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });

  harness.document.visibilityState = "hidden";
  harness.document.dispatchEvent("visibilitychange");
  assert.equal(client.timer, null);

  harness.document.visibilityState = "visible";
  harness.document.dispatchEvent("visibilitychange");
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 2);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
});

class FakeEventSource {
  constructor(url) {
    this.url = url;
    this.readyState = 0;
    this.closed = false;
    this.listeners = new Map();
    FakeEventSource.instances.push(this);
  }
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) {
      this.listeners.set(type, []);
    }
    this.listeners.get(type).push(fn);
  }
  dispatch(type, event = {}) {
    for (const fn of this.listeners.get(type) || []) {
      fn(event);
    }
  }
  close() {
    this.closed = true;
    this.readyState = 2;
  }
}
FakeEventSource.instances = [];

function createTestRoot(harness, attrs = {}) {
  const root = new FakeElement("main", { id: "root-main", "data-board-main": "", ...attrs });
  root.ownerDocument = harness.document;
  harness.document.children = [root];
  harness.document.querySelector = (selector) => (selector === "main[data-board-main]" ? root : null);
  harness.document.querySelectorAll = () => [];
  return root;
}

async function flushMicrotasks() {
  await new Promise((resolve) => setImmediate(resolve));
}

for (const order of ["open-ready", "ready-open"]) {
  test(`first SSE connection ${order} performs exactly one catch-up`, async () => {
    FakeEventSource.instances = [];
    const harness = createHarness({
      initialTestHooks: {},
      pageResponses: [{ status: 304, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-INIT"' : null } }],
    });
    const Client = loadClient(extractBoardLiveRefreshScript(), harness);
    const client = new Client(createTestRoot(harness, { "data-board-etag": '"ETAG-INIT"' }), {
      EventSource: FakeEventSource,
      fetch: harness.fetchImpl,
      setTimeout: harness.setTimeoutImpl,
      clearTimeout: harness.clearTimeoutImpl,
      random: harness.randomImpl,
      now: harness.nowImpl,
      document: harness.document,
      window: harness.window,
      DOMParser: FakeDOMParser,
    });
    const es = FakeEventSource.instances[0];
    es.readyState = 1;
    if (order === "open-ready") {
      es.dispatch("open");
      es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-first" }) });
    } else {
      es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-first" }) });
      es.dispatch("open");
    }
    await flushMicrotasks();
    const pageFetches = harness.fetchCalls.filter(({ url }) => url === "/");
    assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
    assert.equal(pageFetches.length, 1);
    assert.equal(pageFetches[0].options.headers["If-None-Match"], '"ETAG-INIT"');
    assert.equal(client.staleStatus, null);
    client.stop();
  });
}

test("first ready watermark catch-up reconciles the HTML snapshot race once", async () => {
  FakeEventSource.instances = [];
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [
      { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-RACE"' : null }, text: "<main data-board-main><div id=\"caught-from-snapshot-race\"></div></main>" },
    ],
  });
  const Client = loadClient(extractBoardLiveRefreshScript(), harness);
  const root = createTestRoot(harness);
  const client = new Client(root, {
    EventSource: FakeEventSource,
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });
  const es = FakeEventSource.instances[0];
  es.readyState = 1;
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-after-snapshot" }) });
  es.dispatch("open");
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 1);
  assert.equal(root.querySelector("#caught-from-snapshot-race").id, "caught-from-snapshot-race");
  client.stop();
});

test("live refresh preserves the served template Mermaid disclosure state", () => {
  const template = fs.readFileSync(path.join(__dirname, "board_assets", "board_served_page.tmpl"), "utf8");
  const disclosure = template.match(/<details[^>]*>\s*<summary>Mermaid source[\s\S]*?<\/details>/);
  assert.ok(disclosure, "served template must contain the Mermaid disclosure");
  const harness = createHarness({ initialTestHooks: {} });
  const Client = loadClient(extractBoardLiveRefreshScript(), harness);
  const root = createTestRoot(harness);
  root.innerHTML = disclosure[0];
  const client = new Client(root, {
    EventSource: null,
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });
  const id = "#planning-graph-mermaid-source";
  assert.ok(root.querySelector(id));
  root.querySelector(id).open = true;
  client.refreshContent(disclosure[0]);
  assert.equal(root.querySelector(id).open, true);
  root.querySelector(id).open = false;
  client.refreshContent(disclosure[0]);
  assert.equal(root.querySelector(id).open, false);
  client.close();
});

test("SSE ready and board_changed pause idle polling and refresh on demand", async () => {
  FakeEventSource.instances = [];
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [
      { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-SSE-1"' : null }, text: "<div id=\"sse-updated\"></div>" },
      { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-SSE-2"' : null }, text: "<div id=\"sse-updated\"></div>" },
    ],
  });
  harness.window.EventSource = FakeEventSource;
  const scriptSource = extractBoardLiveRefreshScript();
  const Client = loadClient(scriptSource, harness);
  const root = createTestRoot(harness, { "data-board-events-endpoint": "/api/events" });
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });

  assert.equal(FakeEventSource.instances.length, 1);
  const es = FakeEventSource.instances[0];
  assert.equal(es.url, "/api/events");
  assert.equal(harness.timers.size, 0);

  es.readyState = 1;
  es.dispatch("ready");
  await flushMicrotasks();
  assert.equal(client.sseConnected, true);
  assert.equal(client.staleStatus, null);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 1);

  client.markStale();
  es.dispatch("board_changed");
  await flushMicrotasks();

  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 2);
  assert.equal(client.staleStatus, null);
  assert.equal(client.timer, null);
  assert.equal(harness.timers.size, 0);
  assert.equal(root.children[0].getAttribute("id"), "sse-updated");

  client.close();
  assert.equal(es.closed, true);
  assert.equal(client.eventSource, null);
  assert.equal(client.timer, null);
});

test("watermark polling failure falls back to polling and recovery catches up", async () => {
  FakeEventSource.instances = [];
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [
      { status: 304, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-1"' : null } },
      { status: 304, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-1"' : null } },
    ],
  });
  const Client = loadClient(extractBoardLiveRefreshScript(), harness);
  const client = new Client(createTestRoot(harness, { "data-board-etag": '"ETAG-1"' }), {
    eventsEndpoint: "/api/events",
    EventSource: FakeEventSource,
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });
  const es = FakeEventSource.instances[0];
  es.readyState = 1;
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-1" }) });
  await flushMicrotasks();
  es.dispatch("board_error");
  assert.equal(client.sseConnected, false);
  assert.equal(client.staleStatus, "stale");
  assert.equal(harness.timers.size, 1);
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-1" }) });
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 2);
  assert.equal(client.sseConnected, true);
  assert.equal(client.staleStatus, null);
  assert.equal(harness.timers.size, 0);
  client.close();
});

test("SSE error falls back to exponential backoff polling until SSE reconnects", async () => {
  FakeEventSource.instances = [];
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [
      { status: 304, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-1"' : null } },
      { status: 304, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-1"' : null } },
    ],
  });
  const scriptSource = extractBoardLiveRefreshScript();
  const Client = loadClient(scriptSource, harness);
  const root = createTestRoot(harness, { "data-board-etag": '"ETAG-1"' });
  const client = new Client(root, {
    eventsEndpoint: "/custom/events",
    EventSource: FakeEventSource,
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });

  const es = FakeEventSource.instances[0];
  assert.equal(es.url, "/custom/events");
  es.dispatch("error");
  assert.equal(client.sseConnected, false);
  assert.equal(client.staleStatus, "stale");
  assert.equal(harness.timers.size, 1);

  // Repeated SSE error while fallback timer is already scheduled does not duplicate timers.
  es.dispatch("error");
  assert.equal(harness.timers.size, 1);

  // A fallback poll succeeds while SSE is still degraded, restoring normal intervalMs polling.
  const scheduled = Array.from(harness.timers.values())[0];
  harness.timers.delete(scheduled.id);
  scheduled.fn();
  await flushMicrotasks();
  assert.equal(client.staleStatus, null);
  assert.equal(harness.timers.size, 1);
  assert.equal(harness.timerDelays[harness.timerDelays.length - 1], 15000);

  // Reconnect still catches up after a successful fallback poll.
  es.dispatch("open");
  assert.equal(client.sseConnected, true);
  assert.equal(client.timer, null);
  assert.equal(harness.timers.size, 0);
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 2);
  assert.equal(harness.timers.size, 0);

  client.stop();
  assert.equal(es.closed, true);
});

test("SSE closes when page hidden and reconnects with fresh EventSource when visible", async () => {
  FakeEventSource.instances = [];
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: Array.from({ length: 3 }, () => ({ status: 304, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-1"' : null } })),
  });
  const scriptSource = extractBoardLiveRefreshScript();
  const Client = loadClient(scriptSource, harness);
  const root = createTestRoot(harness, { "data-board-etag": '"ETAG-1"' });
  const client = new Client(root, {
    EventSource: FakeEventSource,
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });

  const firstES = FakeEventSource.instances[0];
  firstES.dispatch("open");
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 1);

  harness.document.visibilityState = "hidden";
  harness.document.dispatchEvent("visibilitychange");
  assert.equal(firstES.closed, true);
  assert.equal(client.eventSource, null);
  assert.equal(client.sseConnected, false);

  // Late events after close must be ignored cleanly.
  firstES.dispatch("board_changed");
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 1);

  harness.document.visibilityState = "visible";
  harness.document.dispatchEvent("visibilitychange");
  assert.equal(FakeEventSource.instances.length, 2);
  const secondES = FakeEventSource.instances[1];
  assert.equal(secondES.closed, false);

  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 2);
  assert.equal(harness.timers.size, 1);

  secondES.dispatch("ready");
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 3);
  assert.equal(client.timer, null);
  assert.equal(harness.timers.size, 0);
});

test("EventSource construction error falls back cleanly to periodic polling", async () => {
  class ThrowingEventSource {
    constructor() {
      throw new Error("blocked");
    }
  }
  const harness = createHarness({ initialTestHooks: {} });
  const scriptSource = extractBoardLiveRefreshScript();
  const Client = loadClient(scriptSource, harness);
  const root = createTestRoot(harness);
  const client = new Client(root, {
    EventSource: ThrowingEventSource,
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });

  assert.equal(client.eventSource, null);
  assert.equal(harness.timers.size, 1);
  assert.equal(harness.timerDelays[0], 15000);
  client.stop();
  assert.equal(harness.timers.size, 0);
});

test("auto-bootstrapped client uses data-board-events-endpoint or /api/events", async () => {
  FakeEventSource.instances = [];
  const harness = createHarness({ initialTestHooks: {} });
  harness.window.EventSource = FakeEventSource;
  createTestRoot(harness, { "data-board-events-endpoint": "/api/events" });
  const scriptSource = extractBoardLiveRefreshScript();
  loadClient(scriptSource, harness);

  assert.equal(FakeEventSource.instances.length, 1);
  assert.equal(FakeEventSource.instances[0].url, "/api/events");
  harness.window.__rhizomeBoardLiveClient.stop();
  assert.equal(FakeEventSource.instances[0].closed, true);
});

test("SSE reconnect coalesces open and changed ready catch-up refreshes", async () => {
  FakeEventSource.instances = [];
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [
      { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-REC-1"' : null }, text: "<div id=\"reconnected-open\"></div>" },
      { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-REC-2"' : null }, text: "<div id=\"reconnected-watermark\"></div>" },
      { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-REC-3"' : null }, text: "<div id=\"reconnected-watermark\"></div>" },
    ],
  });
  harness.window.EventSource = FakeEventSource;
  const scriptSource = extractBoardLiveRefreshScript();
  const Client = loadClient(scriptSource, harness);
  const root = createTestRoot(harness, { "data-board-events-endpoint": "/api/events" });
  const client = new Client(root, {
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    random: harness.randomImpl,
    now: harness.nowImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });

  const es = FakeEventSource.instances[0];
  es.readyState = 1;
  es.dispatch("open");
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-1" }) });
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 1);
  assert.equal(root.children[0].getAttribute("id"), "reconnected-open");

  // Simulate SSE interruption followed by EventSource reconnection.
  es.dispatch("error");
  assert.equal(client.sseConnected, false);
  assert.equal(client.staleStatus, "stale");

  // Reconnect "open" must clear stale status and trigger an immediate catch-up fetch.
  es.readyState = 1;
  es.dispatch("open");
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-2" }) });
  await flushMicrotasks();
  assert.equal(client.sseConnected, true);
  assert.equal(client.staleStatus, null);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 2);
  assert.equal(root.children[0].getAttribute("id"), "reconnected-watermark");

  // Ready event carrying the unchanged watermark must not double-fetch.
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-2" }) });
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 2);

  // Ready event carrying a new watermark (missed update across server restart/reconnect) refreshes immediately.
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-3" }) });
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 3);
  assert.equal(root.children[0].getAttribute("id"), "reconnected-watermark");

  client.stop();
});

test("SSE changes during an HTML refresh queue a later refresh without overlapping requests", async () => {
  FakeEventSource.instances = [];
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [
      { text: "<div id=\"older\"></div>" },
      { text: "<div id=\"newer\"></div>" },
    ],
  });
  let finishFirstPage;
  const firstPage = new Promise((resolve) => { finishFirstPage = resolve; });
  let pageCalls = 0;
  const fetchImpl = async (url, options) => {
    const response = await harness.fetchImpl(url, options);
    if (url === "/" && ++pageCalls === 1) {
      return { ...response, text: () => firstPage };
    }
    return response;
  };
  const Client = loadClient(extractBoardLiveRefreshScript(), harness);
  const root = createTestRoot(harness);
  const client = new Client(root, {
    EventSource: FakeEventSource,
    fetch: fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });
  const es = FakeEventSource.instances[0];
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-1" }) });
  es.dispatch("board_changed", { data: JSON.stringify({ watermark: "wm-2" }) });
  await flushMicrotasks();
  es.dispatch("board_changed", { data: JSON.stringify({ watermark: "wm-3" }) });
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 1);

  finishFirstPage("<div id=\"older\"></div>");
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 2);
  assert.equal(root.children[0].id, "newer");
  client.stop();
});

test("integrated search, live refresh, second search, and back preserve DOM and state", async () => {
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [
      {
        status: 200,
        ok: true,
        headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-SEARCH-1"' : null },
        text: '<main data-board-main data-board-etag="&#34;ETAG-SEARCH-1&#34;"><section data-board-search-section><h2>Replacement placeholder</h2></section><details id="open-one"></details><details id="closed-one" open></details></main>',
      },
    ],
  });

  const root = new FakeElement("main", { id: "root-main", "data-board-main": "" });
  root.ownerDocument = harness.document;
  const searchSection = new FakeElement("section", { "data-board-search-section": "" });
  searchSection.ownerDocument = harness.document;
  const form = new FakeElement("form", { "data-board-search-form": "" });
  const input = new FakeElement("input", { id: "board-search-query", name: "search", value: "" });
  const select = new FakeElement("select", { name: "entity_type" });
  for (const value of ["all", "issue", "comment"]) {
    select.appendChild(new FakeElement("option", { value }));
  }
  select.value = "all";
  const submit = new FakeElement("button", { type: "submit" });
  const status = new FakeElement("div", { "data-board-search-status": "" });
  const results = new FakeElement("div", { "data-board-search-results": "" });
  form.appendChild(input);
  form.appendChild(select);
  form.appendChild(submit);
  searchSection.appendChild(form);
  searchSection.appendChild(status);
  searchSection.appendChild(results);
  root.appendChild(searchSection);

  const openDetail = new FakeElement("details", { id: "open-one" });
  openDetail.open = true;
  const closedDetail = new FakeElement("details", { id: "closed-one" });
  closedDetail.open = false;
  root.appendChild(openDetail);
  root.appendChild(closedDetail);

  harness.document.children = [root];
  harness.document.querySelector = (selector) => (selector === "main[data-board-main]" ? root : null);
  harness.document.querySelectorAll = () => [];
  harness.document.activeElement = input;
  input.selectionStart = 1;
  input.selectionEnd = 4;
  input.selectionDirection = "forward";
  harness.window.scrollY = 88;

  loadClient(extractBoardLiveRefreshScript(), harness);
  const searchContext = vm.createContext(harness.context);
  vm.runInContext(extractBoardSearchScript(), searchContext, { filename: "board_search.js" });
  const liveClient = harness.window.__rhizomeBoardLiveClient;
  const searchClient = harness.window.__rhizomeBoardSearchClient;
  assert.ok(liveClient);
  assert.ok(searchClient);

  let searchRequests = 0;
  searchClient.fetchImpl = async (url) => {
    searchRequests += 1;
    const isAlpha = url.includes("q=alpha");
    const isBeta = url.includes("q=beta");
    const title = isAlpha ? "Alpha result" : (isBeta ? "Beta result" : "Back result");
    return {
      ok: true,
      status: 200,
      headers: { get: () => "" },
      json: async () => ({
        results: [{ entity_type: "issue", entity_id: title, issue_id: "ISSUE-1", title, snippet: title }],
        next_cursor: null,
        has_more: false,
      }),
    };
  };

  input.value = "alpha";
  select.value = "issue";
  let prevented = 0;
  form.listeners.submit[0]({ preventDefault: () => { prevented += 1; } });
  await flushMicrotasks();
  assert.equal(prevented, 1);
  assert.equal(searchRequests, 1);
  assert.equal(results.querySelector("[data-board-search-result]").children[0].textContent, "Alpha result");

  await liveClient.refresh(false);
  assert.equal(root.querySelector("[data-board-search-section]"), searchSection);
  assert.equal(form.listeners.submit.length, 1);
  assert.equal(root.querySelectorAll("details[id]").length, 2);
  assert.equal(root.querySelector("#open-one").open, true);
  assert.equal(root.querySelector("#closed-one").open, false);
  assert.equal(harness.document.activeElement, input);
  assert.equal(input.selectionStart, 1);
  assert.equal(input.selectionEnd, 4);
  assert.equal(harness.window.scrollY, 88);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/search").length, 0);

  input.value = "beta";
  select.value = "comment";
  form.listeners.submit[0]({ preventDefault: () => {} });
  await flushMicrotasks();
  assert.equal(searchRequests, 2);
  assert.equal(results.querySelector("[data-board-search-result]").children[0].textContent, "Beta result");

  harness.window.history.back();
  await flushMicrotasks();
  assert.equal(searchRequests, 3);
  assert.equal(input.value, "alpha");
  assert.equal(select.value, "issue");
  assert.equal(results.querySelector("[data-board-search-result]").children[0].textContent, "Alpha result");
  assert.equal(harness.window.location.search, "?q=alpha&entity_type=issue");
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 1);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/search").length, 0);
  liveClient.stop();
});

test("failed reconnect conditional HTML fetch retries while SSE stays connected", async () => {
  FakeEventSource.instances = [];
  const harness = createHarness({
    initialTestHooks: {},
    pageResponses: [
      { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-NEW"' : null }, text: "<div id=\"initial-catch-up\"></div>" },
      { status: 503, ok: false },
      { status: 200, ok: true, headers: { get: (name) => (name === "ETag" || name === "X-Board-ETag") ? '"ETAG-NEW"' : null }, text: "<div id=\"caught-up\"></div>" },
    ],
  });
  const Client = loadClient(extractBoardLiveRefreshScript(), harness);
  const root = createTestRoot(harness, { "data-board-etag": '"ETAG-OLD"' });
  const client = new Client(root, {
    EventSource: FakeEventSource,
    fetch: harness.fetchImpl,
    setTimeout: harness.setTimeoutImpl,
    clearTimeout: harness.clearTimeoutImpl,
    document: harness.document,
    window: harness.window,
    DOMParser: FakeDOMParser,
  });
  const es = FakeEventSource.instances[0];
  es.readyState = 1;
  es.dispatch("open");
  await flushMicrotasks();
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 1);

  es.dispatch("error");
  es.dispatch("open");
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-2" }) });
  await flushMicrotasks();
  assert.equal(client.sseConnected, true);
  assert.equal(client.needsReconnectRefresh, true);
  assert.equal(client.staleStatus, "stale");
  assert.equal(harness.timers.size, 1);
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/").length, 2);

  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-2" }) });
  assert.equal(client.staleStatus, "stale");
  assert.equal(harness.timers.size, 1);
  const scheduled = Array.from(harness.timers.values())[0];
  harness.timers.delete(scheduled.id);
  scheduled.fn();
  await flushMicrotasks();

  const pageFetches = harness.fetchCalls.filter(({ url }) => url === "/");
  assert.equal(harness.fetchCalls.filter(({ url }) => url === "/api/board").length, 0);
  assert.equal(pageFetches.length, 3);
  assert.equal(pageFetches[1].options.headers["If-None-Match"], '"ETAG-NEW"');
  assert.equal(pageFetches[2].options.headers["If-None-Match"], '"ETAG-NEW"');
  assert.equal(client.needsReconnectRefresh, false);
  assert.equal(client.staleStatus, null);
  assert.equal(client.etag, '"ETAG-NEW"');
  assert.equal(harness.timers.size, 0);
  assert.equal(root.children[0].id, "caught-up");
  client.stop();
});
