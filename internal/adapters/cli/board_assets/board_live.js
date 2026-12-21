(function(){
  class BoardLiveClient {
    constructor(root, options){
      options = options || {};
      this.root = root;
      this.documentImpl = options.document || document;
      this.windowImpl = options.window || window;
      this.fetchImpl = options.fetch
        || (this.windowImpl && typeof this.windowImpl.fetch === "function" ? this.windowImpl.fetch.bind(this.windowImpl) : fetch);
      this.setTimeoutImpl = options.setTimeout
        || (this.windowImpl && typeof this.windowImpl.setTimeout === "function" ? this.windowImpl.setTimeout.bind(this.windowImpl) : setTimeout);
      this.clearTimeoutImpl = options.clearTimeout
        || (this.windowImpl && typeof this.windowImpl.clearTimeout === "function" ? this.windowImpl.clearTimeout.bind(this.windowImpl) : clearTimeout);
      this.randomImpl = options.random || Math.random;
      this.nowImpl = options.now || (() => new Date());
      this.domParserImpl = options.DOMParser || DOMParser;
      this.endpoint = options.endpoint || "/api/board";
      this.pageRoute = options.pageRoute || "/";
      this.eventsEndpoint = options.eventsEndpoint !== undefined && options.eventsEndpoint !== null
        ? options.eventsEndpoint
        : ((root && typeof root.getAttribute === "function" && root.getAttribute("data-board-events-endpoint")) || "/api/events");
      const windowEventSource = this.windowImpl && typeof this.windowImpl.EventSource === "function"
        ? this.windowImpl.EventSource
        : null;
      this.eventSourceImpl = options.EventSource !== undefined
        ? options.EventSource
        : (windowEventSource || (typeof EventSource === "function" ? EventSource : null));
      this.intervalMs = options.intervalMs || 15000;
      this.backoffMs = options.backoffMs || 1000;
      this.maxBackoffMs = options.maxBackoffMs || 30000;
      this.timer = null;
      this.eventSource = null;
      this.sseConnected = false;
      this.needsReconnectRefresh = false;
      this.lastWatermark = "";
      this.refreshPromise = null;
      this.refreshQueued = false;
      this.listenersBound = false;
      this.sseConnectionEstablished = false;
      const rootETag = root && typeof root.getAttribute === "function"
        ? root.getAttribute("data-board-etag")
        : "";
      this.etag = options.etag || (this.isUsableBoardETag(rootETag) ? rootETag.trim() : "");
      this.lastSuccessfulRefreshAt = null;
      this.staleStatus = null;
      this.isHidden = this.documentImpl.visibilityState === "hidden";
      this.statusElement = null;
      this.start();
    }

    start(){
      this.stop();
      if (!this.listenersBound) {
        this.documentImpl.addEventListener("visibilitychange", this.handleVisibilityChange);
        this.windowImpl.addEventListener("pagehide", this.handlePageHide);
        this.listenersBound = true;
      }
      if (!this.isHidden) {
        if (!this.connectEvents()) {
          this.schedule();
        }
      }
    }

    clearTimer(){
      if (this.timer !== null) {
        this.clearTimeoutImpl(this.timer);
        this.timer = null;
      }
    }

    closeEvents(){
      const es = this.eventSource;
      this.eventSource = null;
      this.sseConnected = false;
      if (es && typeof es.close === "function") {
        es.close();
      }
    }

    stop(){
      this.clearTimer();
      this.closeEvents();
      this.needsReconnectRefresh = false;
      this.refreshQueued = false;
    }

    close(){
      this.stop();
    }

    extractWatermark(event){
      if (!event || typeof event.data !== "string" || event.data === "") {
        return "";
      }
      try {
        const parsed = JSON.parse(event.data);
        return parsed && typeof parsed.watermark === "string" ? parsed.watermark : "";
      } catch (error) {
        return "";
      }
    }

    connectEvents(){
      if (this.isHidden || !this.eventSourceImpl || !this.eventsEndpoint) {
        return false;
      }
      if (this.eventSource) {
        return true;
      }
      let es = null;
      try {
        es = new this.eventSourceImpl(this.eventsEndpoint);
      } catch (error) {
        this.eventSource = null;
        this.sseConnected = false;
        return false;
      }
      this.eventSource = es;
      this.sseConnected = false;
      let refreshedOnOpen = false;
      let catchUpStarted = false;
      let reconnecting = this.needsReconnectRefresh;

      const markStreamHealthy = () => {
        if (this.eventSource !== es) {
          return false;
        }
        this.sseConnected = true;
        this.sseConnectionEstablished = true;
        if (!this.needsReconnectRefresh) {
          this.clearTimer();
          this.clearStale();
          this.backoffMs = 1000;
        }
        return true;
      };

      const onOpen = () => {
        const firstConnection = !this.sseConnectionEstablished;
        if (!markStreamHealthy()) {
          return;
        }
        const shouldCatchUp = !catchUpStarted && (firstConnection || reconnecting || this.needsReconnectRefresh);
        catchUpStarted = shouldCatchUp;
        refreshedOnOpen = shouldCatchUp;
        reconnecting = false;
        if (shouldCatchUp) {
          this.refresh(true);
        }
      };

      const onReady = (event) => {
        const firstConnection = !this.sseConnectionEstablished;
        if (!markStreamHealthy()) {
          return;
        }
        const watermark = this.extractWatermark(event);
        const watermarkChanged = Boolean(watermark && this.lastWatermark && watermark !== this.lastWatermark);
        if (watermark) {
          this.lastWatermark = watermark;
        }
        let shouldRefresh = false;
        if (!catchUpStarted && (firstConnection || reconnecting || this.needsReconnectRefresh)) {
          catchUpStarted = true;
          refreshedOnOpen = true;
          reconnecting = false;
          shouldRefresh = true;
        } else {
          // The ready watermark was captured before open started its catch-up.
          shouldRefresh = !refreshedOnOpen && (watermarkChanged || reconnecting ||
            (this.needsReconnectRefresh && this.timer === null && !this.refreshPromise));
        }
        refreshedOnOpen = false;
        reconnecting = false;
        if (shouldRefresh) {
          this.refresh(true);
        }
      };

      const onBoardChanged = (event) => {
        if (!markStreamHealthy()) {
          return;
        }
        const watermark = this.extractWatermark(event);
        if (watermark) {
          this.lastWatermark = watermark;
        }
        this.refresh(true);
      };

      const onError = () => {
        if (this.eventSource !== es) {
          return;
        }
        this.sseConnected = false;
        catchUpStarted = false;
        reconnecting = true;
        this.needsReconnectRefresh = true;
        if (es.readyState === 2) {
          this.closeEvents();
        }
        this.markStale();
        if (!this.isHidden && this.timer === null) {
          this.scheduleWithBackoff();
        }
      };

      if (typeof es.addEventListener === "function") {
        es.addEventListener("open", onOpen);
        es.addEventListener("ready", onReady);
        es.addEventListener("board_changed", onBoardChanged);
        es.addEventListener("board_error", onError);
        es.addEventListener("error", onError);
      } else {
        es.onopen = onOpen;
        es.onmessage = onBoardChanged;
        es.onerror = onError;
      }
      return true;
    }

    schedule(){
      if (this.isHidden || this.sseConnected) {
        return;
      }
      this.clearTimer();
      this.timer = this.setTimeoutImpl(() => {
        this.timer = null;
        this.refresh(false);
      }, this.intervalMs);
    }

    handleVisibilityChange = () => {
      if (this.documentImpl.visibilityState === "hidden") {
        this.isHidden = true;
        this.stop();
        return;
      }
      this.isHidden = false;
      this.needsReconnectRefresh = true;
      this.connectEvents();
      this.refresh(true);
    };

    handlePageHide = () => {
      this.isHidden = true;
      this.stop();
    };

    refresh(immediate){
      if (this.isHidden && !immediate) {
        return Promise.resolve();
      }
      if (this.refreshPromise) {
        this.refreshQueued = true;
        return this.refreshPromise;
      }
      this.clearTimer();
      this.needsReconnectRefresh = true;
      this.refreshPromise = this.refreshOnce().finally(() => {
        this.refreshPromise = null;
        if (this.refreshQueued) {
          this.refreshQueued = false;
          if (!this.isHidden) {
            return this.refresh(true);
          }
        }
      });
      return this.refreshPromise;
    }

    async refreshOnce(){
      try {
        const headers = this.etag ? {"If-None-Match": this.etag} : {};
        const response = await this.fetchImpl(this.pageRoute, {headers, cache: "no-store"});
        if (response.status === 304) {
          if (!this.etag) {
            throw new Error("unexpected 304 without client validator");
          }
          const rawETag = response.headers && typeof response.headers.get === "function" ? response.headers.get("ETag") : null;
          const rawBoardETag = response.headers && typeof response.headers.get === "function" ? response.headers.get("X-Board-ETag") : null;
          if ((rawETag !== null && rawETag !== "") || (rawBoardETag !== null && rawBoardETag !== "")) {
            const responseETag = this.extractBoardValidator(response.headers);
            if (!responseETag || responseETag !== this.etag) {
              throw new Error("mismatched 304 board validator");
            }
          }
          this.lastSuccessfulRefreshAt = this.nowImpl();
          this.needsReconnectRefresh = false;
          this.clearStale();
          this.backoffMs = 1000;
          this.schedule();
          return;
        }
        if (!response.ok) {
          throw new Error("request failed");
        }
        const pageETag = this.extractBoardValidator(response.headers);
        if (!pageETag) {
          throw new Error("missing or invalid board page validator");
        }
        let body;
        if (typeof response.text === "function") {
          body = await response.text();
        } else {
          body = response.body;
        }
        if (!this.refreshContent(body, pageETag)) {
          throw new Error("board page has no usable board main");
        }
        this.etag = pageETag;
        this.needsReconnectRefresh = false;
        this.clearStale();
        this.backoffMs = 1000;
        this.schedule();
      } catch (error) {
        this.markStale();
        this.scheduleWithBackoff();
      }
    }

    extractBoardValidator(headers){
      if (!headers || typeof headers.get !== "function") {
        return null;
      }
      const rawETag = headers.get("ETag");
      const rawBoardETag = headers.get("X-Board-ETag");
      const hasETag = typeof rawETag === "string" && rawETag !== "";
      const hasBoardETag = typeof rawBoardETag === "string" && rawBoardETag !== "";
      if (hasETag && hasBoardETag) {
        if (!this.isUsableBoardETag(rawETag) || !this.isUsableBoardETag(rawBoardETag)) {
          return null;
        }
        const trimmedETag = rawETag.trim();
        if (trimmedETag !== rawBoardETag.trim()) {
          return null;
        }
        return trimmedETag;
      }
      if (hasETag) {
        return this.isUsableBoardETag(rawETag) ? rawETag.trim() : null;
      }
      if (hasBoardETag) {
        return this.isUsableBoardETag(rawBoardETag) ? rawBoardETag.trim() : null;
      }
      return null;
    }

    isUsableBoardETag(value){
      if (typeof value !== "string") {
        return false;
      }
      const trimmed = value.trim();
      return /^"[\x21\x23-\x7e\x80-\xff]*"$/.test(trimmed);
    }

    refreshContent(body, expectedETag){
      const parser = new this.domParserImpl();
      const doc = parser.parseFromString(body, "text/html");
      const newMain = doc.querySelector("main[data-board-main]");
      if (!newMain || !this.root) {
        return false;
      }
      if (expectedETag && typeof newMain.getAttribute === "function") {
        const embeddedETag = newMain.getAttribute("data-board-etag");
        if (embeddedETag !== null && embeddedETag !== "") {
          if (!this.isUsableBoardETag(embeddedETag) || embeddedETag.trim() !== expectedETag) {
            return false;
          }
        }
      }
      const previousDetailStates = new Map();
      this.root.querySelectorAll("details[id]").forEach((detail) => {
        previousDetailStates.set(detail.id, !!detail.open);
      });
      const activeElement = this.documentImpl.activeElement;
      const focusedID = activeElement && activeElement.id ? activeElement.id : "";
      const selectionStart = activeElement && typeof activeElement.selectionStart === "number" ? activeElement.selectionStart : null;
      const selectionEnd = activeElement && typeof activeElement.selectionEnd === "number" ? activeElement.selectionEnd : null;
      const selectionDirection = activeElement && typeof activeElement.selectionDirection === "string" ? activeElement.selectionDirection : null;
      const previousScrollY = this.windowImpl.scrollY;

      const existingSearch = this.root.querySelector("[data-board-search-section]");
      const replacementSearch = newMain.querySelector("[data-board-search-section]");
      if (existingSearch && replacementSearch) {
        replacementSearch.parentNode.replaceChild(existingSearch, replacementSearch);
      }
      this.root.replaceChildren(...newMain.childNodes);
      this.root.querySelectorAll("details[id]").forEach((detail) => {
        if (previousDetailStates.has(detail.id)) {
          detail.open = previousDetailStates.get(detail.id);
        }
      });
      if (activeElement && existingSearch && this.root.contains(existingSearch) && existingSearch.contains(activeElement)) {
        activeElement.focus();
        this.restoreSelection(activeElement, selectionStart, selectionEnd, selectionDirection);
      } else if (focusedID) {
        const nextFocusTarget = this.root.querySelector("#" + focusedID);
        if (nextFocusTarget) {
          nextFocusTarget.focus();
          this.restoreSelection(nextFocusTarget, selectionStart, selectionEnd, selectionDirection);
        }
      }
      this.windowImpl.scrollTo(0, previousScrollY);
      if (expectedETag && typeof this.root.setAttribute === "function") {
        this.root.setAttribute("data-board-etag", expectedETag);
      }
      this.lastSuccessfulRefreshAt = this.nowImpl();
      this.renderStaleStatus();
      return true;
    }

    restoreSelection(element, start, end, direction){
      if (!element || start === null || end === null) {
        return;
      }
      if (typeof element.setSelectionRange === "function") {
        element.setSelectionRange(start, end, direction || "none");
      }
    }

    markStale(){
      this.staleStatus = "stale";
      this.renderStaleStatus();
    }

    clearStale(){
      this.staleStatus = null;
      this.renderStaleStatus();
    }

    scheduleWithBackoff(){
      if (this.isHidden || (this.sseConnected && !this.needsReconnectRefresh)) {
        return;
      }
      this.clearTimer();
      const baseDelay = this.backoffMs;
      const nextBackoff = Math.min(baseDelay * 2, this.maxBackoffMs);
      const jitter = Math.max(0, Math.min(1, this.randomImpl()));
      const delay = nextBackoff * (0.75 + jitter * 0.5);
      this.backoffMs = nextBackoff;
      this.timer = this.setTimeoutImpl(() => {
        this.timer = null;
        this.refresh(false);
      }, delay);
    }

    renderStaleStatus(){
      if (!this.root) {
        return;
      }
      if (!this.statusElement) {
        this.statusElement = this.documentImpl.createElement("div");
        this.statusElement.id = "board-refresh-status";
        this.statusElement.setAttribute("role", "status");
        this.statusElement.setAttribute("aria-live", "polite");
        this.statusElement.style.cssText = "margin-bottom: 0.75rem; color: #b45309; font-size: 0.875rem;";
        if (this.root.parentNode) {
          this.root.parentNode.insertBefore(this.statusElement, this.root);
        }
      }
      if (this.staleStatus) {
        const stamp = this.lastSuccessfulRefreshAt ? this.lastSuccessfulRefreshAt.toLocaleTimeString() : "unknown";
        this.statusElement.textContent = "stale • last success " + stamp;
        this.statusElement.hidden = false;
        return;
      }
      this.statusElement.textContent = "";
      this.statusElement.hidden = true;
    }
  }

  const root = document.querySelector("main[data-board-main]");
  if (root) {
    const endpoint = root.getAttribute("data-board-endpoint") || "/api/board";
    const pageRoute = root.getAttribute("data-board-route") || "/";
    const eventsEndpoint = root.getAttribute("data-board-events-endpoint") || "/api/events";
    const client = new BoardLiveClient(root, {endpoint: endpoint, pageRoute: pageRoute, eventsEndpoint: eventsEndpoint, intervalMs: 15000});
    window.__rhizomeBoardLiveClient = client;
  }

  if (window.__rhizomeBoardLiveTestHooks) {
    window.__rhizomeBoardLiveTestHooks.BoardLiveClient = BoardLiveClient;
  }
})();
