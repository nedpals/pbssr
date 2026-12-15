// Portable AsyncLocalStorage contract suite executed identically against both
// real Node.js (require('node:async_hooks').AsyncLocalStorage) and real Goja
// (pbssr/asynccontext and pbssr/nodejs).
//
// All cases return deterministic, normalized JSON values and error names/messages
// (never incidental scheduling order or engine-specific stack trace text).
(function initALSContract(root) {
  function normVal(v) {
    if (v === undefined) return '__undefined__';
    return v;
  }

  function normErr(e) {
    if (e && typeof e === 'object') {
      return {
        name: typeof e.name === 'string' ? e.name : 'Error',
        message: typeof e.message === 'string' ? e.message : String(e),
      };
    }
    return { name: 'Thrown', message: String(e) };
  }

  function catchType(fn) {
    try {
      fn();
      return { threw: false };
    } catch (e) {
      return { threw: true, name: e && e.name ? String(e.name) : typeof e };
    }
  }

  function delayZero(value) {
    return new Promise(function (resolve) {
      setTimeout(function (v) {
        resolve(v);
      }, 0, value);
    });
  }

  function microtask(fn) {
    return new Promise(function (resolve, reject) {
      queueMicrotask(function () {
        try {
          resolve(fn());
        } catch (e) {
          reject(e);
        }
      });
    });
  }

  async function runAll(AsyncLocalStorage) {
    const out = {};

    // 1. Outside any run(), getStore() returns undefined.
    {
      const als = new AsyncLocalStorage();
      out.outside_undefined = {
        before: normVal(als.getStore()),
        instanceofOK: als instanceof AsyncLocalStorage,
        protoRun: typeof AsyncLocalStorage.prototype.run,
        protoGetStore: typeof AsyncLocalStorage.prototype.getStore,
      };
    }

    // 2. Constructor and method validation errors.
    {
      const als = new AsyncLocalStorage();
      const detachedGet = als.getStore;
      const detachedRun = als.run;
      out.validation_errors = {
        callWithoutNew: catchType(function () {
          AsyncLocalStorage();
        }),
        nonFunctionCallback: catchType(function () {
          als.run('x', 123);
        }),
        missingCallback: catchType(function () {
          als.run('x');
        }),
        detachedGetStore: catchType(function () {
          detachedGet();
        }),
        detachedRun: catchType(function () {
          detachedRun('x', function () {
            return 1;
          });
        }),
      };
    }

    // 3. Synchronous run(), return value, and forwarded arguments.
    {
      const als = new AsyncLocalStorage();
      const result = als.run(
        { req: 'sync-1' },
        function (a, b, c) {
          return {
            store: als.getStore(),
            args: [a, b, c],
          };
        },
        10,
        'two',
        true
      );
      out.sync_run_and_args = {
        result: result,
        after: normVal(als.getStore()),
      };
    }

    // 4. Ordinary JS values including falsy values and undefined shadowing.
    {
      const als = new AsyncLocalStorage();
      out.falsy_and_undefined_shadowing = als.run('outer', function () {
        const values = [null, 0, false, '', undefined, { nested: [1, 2] }];
        const seen = [];
        for (let i = 0; i < values.length; i++) {
          const v = values[i];
          const inner = als.run(v, function () {
            return normVal(als.getStore());
          });
          seen.push({ inner: inner, restored: normVal(als.getStore()) });
        }
        return seen;
      });
    }

    // 5. Nested scopes and synchronous throw restoration.
    {
      const als = new AsyncLocalStorage();
      let insideInner = null;
      let caught = null;
      let afterInnerCatch = null;
      const outerRes = als.run('outer', function () {
        try {
          als.run('inner', function () {
            insideInner = als.getStore();
            throw new Error('sync-boom');
          });
        } catch (e) {
          caught = normErr(e);
          afterInnerCatch = als.getStore();
        }
        return als.getStore();
      });
      out.nested_sync_throw = {
        insideInner: normVal(insideInner),
        caught: caught,
        afterInnerCatch: normVal(afterInnerCatch),
        outerRes: normVal(outerRes),
        outsideAfter: normVal(als.getStore()),
      };
    }

    // 6. Async/await, Promise.then, catch, finally, and outer chaining.
    {
      const als = new AsyncLocalStorage();
      const innerPromise = als.run('req-async', async function () {
        const s0 = als.getStore();
        await Promise.resolve();
        const s1 = als.getStore();
        const fromThen = await Promise.resolve('v').then(function (v) {
          return v + ':' + als.getStore();
        });
        const fromCatch = await Promise.reject(new Error('rj')).catch(function (e) {
          return e.message + ':' + als.getStore();
        });
        let finallyStore = null;
        await Promise.resolve('ok').finally(function () {
          finallyStore = als.getStore();
        });
        const s2 = als.getStore();
        return {
          s0: s0,
          s1: s1,
          fromThen: fromThen,
          fromCatch: fromCatch,
          finallyStore: finallyStore,
          s2: s2,
        };
      });
      // Chained OUTSIDE als.run -> must see undefined, not 'req-async'.
      const outerChained = await innerPromise.then(function (res) {
        return {
          inner: res,
          outerThenStore: normVal(als.getStore()),
        };
      });
      out.async_await_and_promises = outerChained;
    }

    // 7. Async rejection restores outer scope and preserves inner catch scope.
    {
      const als = new AsyncLocalStorage();
      const res = await als.run('outer-async', async function () {
        let innerBeforeThrow = null;
        let innerCatchStore = null;
        let outerCatchStore = null;
        let outerErr = null;

        const innerHandled = await als.run('inner-async', function () {
          return Promise.resolve()
            .then(function () {
              innerBeforeThrow = als.getStore();
              throw new Error('inner-reject');
            })
            .catch(function (e) {
              innerCatchStore = als.getStore();
              return normErr(e);
            });
        });

        try {
          await als.run('inner-unhandled', async function () {
            await Promise.resolve();
            throw new Error('propagate-reject');
          });
        } catch (e) {
          outerErr = normErr(e);
          outerCatchStore = als.getStore();
        }

        return {
          innerBeforeThrow: normVal(innerBeforeThrow),
          innerCatchStore: normVal(innerCatchStore),
          innerHandled: innerHandled,
          outerErr: outerErr,
          outerCatchStore: normVal(outerCatchStore),
          afterAll: normVal(als.getStore()),
        };
      });
      out.async_rejection_restoration = {
        result: res,
        outsideAfter: normVal(als.getStore()),
      };
    }

    // 8. Promise.all independent branches never clobber each other.
    {
      const als = new AsyncLocalStorage();
      const branches = await als.run('root', function () {
        return Promise.all([
          als.run('branch-A', async function () {
            const h0 = als.getStore();
            await Promise.resolve();
            const h1 = als.getStore();
            await delayZero('a');
            const h2 = als.getStore();
            const nested = await als.run('branch-A-inner', async function () {
              await Promise.resolve();
              return als.getStore();
            });
            const h3 = als.getStore();
            return [h0, h1, h2, nested, h3];
          }),
          als.run('branch-B', async function () {
            const h0 = als.getStore();
            await delayZero('b');
            const h1 = als.getStore();
            await Promise.resolve();
            const h2 = als.getStore();
            const nested = await als.run('branch-B-inner', async function () {
              await delayZero('b-in');
              return als.getStore();
            });
            const h3 = als.getStore();
            return [h0, h1, h2, nested, h3];
          }),
          (async function () {
            const h0 = als.getStore();
            await Promise.resolve();
            const h1 = als.getStore();
            await delayZero('root');
            const h2 = als.getStore();
            return [h0, h1, h2];
          })(),
        ]);
      });
      out.promise_all_independent_branches = {
        branches: branches,
        outsideAfter: normVal(als.getStore()),
      };
    }

    // 9. Multiple independent AsyncLocalStorage instances do not interfere.
    {
      const alsA = new AsyncLocalStorage();
      const alsB = new AsyncLocalStorage();
      const alsC = new AsyncLocalStorage();

      const res = await alsA.run('A1', async function () {
        const step1 = [normVal(alsA.getStore()), normVal(alsB.getStore()), normVal(alsC.getStore())];
        const parallel = await Promise.all([
          alsB.run('B1', async function () {
            await Promise.resolve();
            const inner = await alsC.run('C1', async function () {
              await delayZero(1);
              return [normVal(alsA.getStore()), normVal(alsB.getStore()), normVal(alsC.getStore())];
            });
            return {
              inner: inner,
              afterC: [normVal(alsA.getStore()), normVal(alsB.getStore()), normVal(alsC.getStore())],
            };
          }),
          alsA.run('A2', async function () {
            await delayZero(2);
            return [normVal(alsA.getStore()), normVal(alsB.getStore()), normVal(alsC.getStore())];
          }),
        ]);
        const step2 = [normVal(alsA.getStore()), normVal(alsB.getStore()), normVal(alsC.getStore())];
        return { step1: step1, parallel: parallel, step2: step2 };
      });
      out.multiple_instances = {
        result: res,
        outside: [normVal(alsA.getStore()), normVal(alsB.getStore()), normVal(alsC.getStore())],
      };
    }

    // 10. Timers (setTimeout 0) and queueMicrotask preserve independent stores.
    {
      const als = new AsyncLocalStorage();
      const results = await Promise.all([
        als.run('timer-1', function () {
          return new Promise(function (resolve) {
            setTimeout(function (tag) {
              const tStore = als.getStore();
              microtask(function () {
                return { tag: tag, timerStore: tStore, microStore: als.getStore() };
              }).then(resolve);
            }, 0, 'first');
          });
        }),
        als.run('timer-2', function () {
          return microtask(function () {
            const mStore = als.getStore();
            return new Promise(function (resolve) {
              setTimeout(function (tag) {
                resolve({ tag: tag, microStore: mStore, timerStore: als.getStore() });
              }, 0, 'second');
            });
          });
        }),
      ]);
      out.timers_and_microtasks = {
        results: results,
        outsideAfter: normVal(als.getStore()),
      };
    }

    // 11. MessageChannel created & posted within als.run preserves store per branch.
    {
      const als = new AsyncLocalStorage();
      const mcResults = await Promise.all([
        als.run('mc-A', function () {
          return new Promise(function (resolve) {
            const ch = new MessageChannel();
            ch.port2.onmessage = function (ev) {
              const store = als.getStore();
              ch.port1.close();
              ch.port2.close();
              resolve({ data: ev.data, store: normVal(store) });
            };
            ch.port1.postMessage('hello-A');
          });
        }),
        als.run('mc-B', function () {
          return new Promise(function (resolve) {
            const ch = new MessageChannel();
            ch.port2.onmessage = function (ev) {
              const store = als.getStore();
              ch.port1.close();
              ch.port2.close();
              resolve({ data: ev.data, store: normVal(store) });
            };
            ch.port1.postMessage('hello-B');
          });
        }),
      ]);
      out.message_channel = {
        results: mcResults,
        outsideAfter: normVal(als.getStore()),
      };
    }

    // 12. Promise reaction uses subscriber's capture context, not resolver's context.
    {
      const als = new AsyncLocalStorage();
      let resolveSub;
      let resolveOutside;
      const pSub = new Promise(function (r) {
        resolveSub = r;
      });
      const pOutside = new Promise(function (r) {
        resolveOutside = r;
      });

      const subResult = als.run('subscriber', function () {
        return pSub.then(function (v) {
          return { val: v, store: normVal(als.getStore()) };
        });
      });
      const outsideResult = pOutside.then(function (v) {
        return { val: v, store: normVal(als.getStore()) };
      });

      const resolvedInside = als.run('resolver', function () {
        resolveSub('ok-sub');
        resolveOutside('ok-out');
        return als.getStore();
      });

      out.external_promise_resolution = {
        resolvedInside: resolvedInside,
        sub: await subResult,
        outside: await outsideResult,
        after: normVal(als.getStore()),
      };
    }

    return out;
  }

  const exported = { runAll: runAll };
  if (typeof module !== 'undefined' && module && module.exports) {
    module.exports = exported;
  }
  if (root) {
    root.__ALS_CONTRACT__ = exported;
  }
})(typeof globalThis !== 'undefined' ? globalThis : this);
