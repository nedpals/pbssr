"use strict";
var __PB_SSR__ = (() => {
  var __defProp = Object.defineProperty;
  var __getOwnPropDesc = Object.getOwnPropertyDescriptor;
  var __getOwnPropNames = Object.getOwnPropertyNames;
  var __hasOwnProp = Object.prototype.hasOwnProperty;
  var __export = (target, all) => {
    for (var name in all)
      __defProp(target, name, { get: all[name], enumerable: true });
  };
  var __copyProps = (to, from, except, desc) => {
    if (from && typeof from === "object" || typeof from === "function") {
      for (let key of __getOwnPropNames(from))
        if (!__hasOwnProp.call(to, key) && key !== except)
          __defProp(to, key, { get: () => from[key], enumerable: !(desc = __getOwnPropDesc(from, key)) || desc.enumerable });
    }
    return to;
  };
  var __toCommonJS = (mod) => __copyProps(__defProp({}, "__esModule", { value: true }), mod);

  // pbssr/examples/extensions/js/entry.ts
  var entry_exports = {};
  __export(entry_exports, {
    asyncRead: () => asyncRead,
    asyncReadAborted: () => asyncReadAborted,
    combined: () => combined,
    nativeRead: () => nativeRead,
    recordScratch: () => recordScratch,
    syncTag: () => syncTag
  });

  // pbssr-native:app:kv
  var __hostRequire = typeof globalThis !== "undefined" ? globalThis.require : void 0;
  if (typeof __hostRequire !== "function") {
    throw new Error("pbssr: native module app:kv requires pbssr/nodejs with require() enabled");
  }
  var __mod;
  try {
    __mod = __hostRequire("app:kv");
  } catch (err) {
    const detail = err && typeof err.message === "string" ? err.message : String(err);
    throw new Error("pbssr: native module app:kv is not registered on this runtime: " + detail);
  }
  if (!__mod || typeof __mod !== "object") {
    throw new Error("pbssr: native module app:kv returned an invalid exports object");
  }
  var get = __mod["get"];
  if (typeof get === "undefined") {
    throw new Error("pbssr: native module app:kv is missing required export get");
  }
  var has = __mod["has"];
  if (typeof has === "undefined") {
    throw new Error("pbssr: native module app:kv is missing required export has");
  }

  // pbssr/examples/extensions/js/entry.ts
  function syncTag(input) {
    const priorScratch = syncExt.getScratch("last");
    syncExt.putScratch("last", input);
    return {
      tagged: syncExt.tag(input),
      runCount: syncExt.runCount(),
      priorScratch
    };
  }
  async function asyncRead(key) {
    return await asyncKV.get(key);
  }
  async function asyncReadAborted(key) {
    const controller = new AbortController();
    const pending = asyncKV.get(key, { signal: controller.signal });
    controller.abort();
    return await pending;
  }
  async function nativeRead(key) {
    const exists = has(key);
    const value = await get(key);
    return { exists, value };
  }
  async function combined(key) {
    const [asyncValue, nativeValue] = await Promise.all([asyncKV.get(key), get(key)]);
    return {
      tagged: syncExt.tag(key),
      asyncValue,
      nativeValue
    };
  }
  function recordScratch(key, value) {
    syncExt.putScratch(key, value);
  }
  return __toCommonJS(entry_exports);
})();
if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }
