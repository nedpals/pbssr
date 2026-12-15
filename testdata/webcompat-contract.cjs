// Portable Web compatibility contract executed against both Node.js native
// Web APIs and PBSSR's Goja runtime/fetch implementations. Outputs contain
// only deterministic normalized JSON values so engine-specific stack traces
// or scheduling details cannot cause false differences.
(function initWebCompatContract(root) {
  function errName(err) {
    if (err && typeof err === 'object' && typeof err.name === 'string') return err.name;
    return typeof err;
  }

  function tryRun(fn) {
    try {
      return { ok: true, value: fn() };
    } catch (err) {
      return { ok: false, error: { name: errName(err) } };
    }
  }

  function bytesOf(chunks) {
    var total = 0;
    var i;
    for (i = 0; i < chunks.length; i++) total += chunks[i].byteLength;
    var merged = new Uint8Array(total);
    var offset = 0;
    for (i = 0; i < chunks.length; i++) {
      merged.set(chunks[i], offset);
      offset += chunks[i].byteLength;
    }
    return Array.from(merged);
  }

  async function collect(readable) {
    var reader = readable.getReader();
    var out = [];
    while (true) {
      var result = await reader.read();
      if (result.done) break;
      out.push(result.value);
    }
    return out;
  }

  async function runRuntime() {
    var out = {};
    var fields = ['href', 'origin', 'protocol', 'username', 'password', 'host', 'hostname', 'port', 'pathname', 'search', 'hash'];
    var urlInputs = [
      ['https://user:pass@example.test:8443/a/b?x=1#top', null],
      ['http://example\t.\norg', 'http://example.org/foo/bar'],
      ['http://example.org/foo/bar', 'http://example.org/foo/bar'],
      ['../up?q=2#h', 'https://example.test/a/b/c'],
      ['//cdn.example.test/lib.js', 'https://example.test/app'],
      ['https://example.test:443/p', null],
      ['http://[2001:db8::1]:8080/x', null],
      ['file:///tmp/a.txt', null],
      ['?q=2', 'https://example.test/search?q=1#old'],
      ['#new', 'https://example.test/search?q=1#old'],
      ['http://example.org/foo/../bar', null],
      ['https://例え.テスト/パス?q=値', null],
      ['not a url', null],
    ];
    out.url = urlInputs.map(function (pair) {
      var input = pair[0];
      var base = pair[1];
      var res = tryRun(function () {
        var u = base == null ? new URL(input) : new URL(input, base);
        var snapshot = {};
        for (var i = 0; i < fields.length; i++) snapshot[fields[i]] = u[fields[i]];
        return snapshot;
      });
      if (res.ok) return res.value;
      return { error: res.error.name };
    });

    var parsedRelative = URL.parse('/a?b=1', 'https://example.test');
    out.urlStatics = {
      canParse: [
        URL.canParse('https://example.test/x'),
        URL.canParse('/x', 'https://example.test'),
        URL.canParse('bad'),
      ],
      parseRelative: parsedRelative ? parsedRelative.href : null,
      parseInvalid: URL.parse('bad'),
    };

    var params = new URLSearchParams('a=1&b=two+words&a=3');
    function snapParams() {
      return {
        string: params.toString(),
        size: params.size,
        a: params.get('a'),
        allA: params.getAll('a'),
        hasB: params.has('b', 'two words'),
        entries: Array.from(params.entries()),
      };
    }
    out.searchParams = [];
    params.append('c', 'hello world');
    out.searchParams.push(snapParams());
    params.set('a', '9');
    out.searchParams.push(snapParams());
    params.delete('b');
    out.searchParams.push(snapParams());
    params.sort();
    out.searchParams.push(snapParams());

    var urlWithParams = new URL('https://example.test/?z=1');
    urlWithParams.searchParams.append('y', '2');
    urlWithParams.search = '?x=hello+world';
    out.searchParams.push({
      urlSearch: urlWithParams.search,
      urlParams: urlWithParams.searchParams.toString(),
      fromRecord: new URLSearchParams({ k: 'v' }).toString(),
      fromPairs: new URLSearchParams([['k', '1'], ['k', '2']]).toString(),
    });

    var encoder = new TextEncoder();
    var fatalError = null;
    try {
      new TextDecoder('utf-8', { fatal: true }).decode(new Uint8Array([0xff]));
    } catch (err) {
      fatalError = errName(err);
    }
    out.encoding = {
      encoderEncoding: encoder.encoding,
      decoderEncoding: new TextDecoder().encoding,
      encoded: Array.from(encoder.encode('Aé😀')),
      roundtrip: new TextDecoder().decode(encoder.encode('héllo 😀')),
      fatalError: fatalError,
      bomDefault: new TextDecoder().decode(new Uint8Array([0xef, 0xbb, 0xbf, 0x41])),
      bomIgnored: new TextDecoder('utf-8', { ignoreBOM: true }).decode(new Uint8Array([0xef, 0xbb, 0xbf, 0x41])),
      atob: atob('SGVsbG8='),
      btoa: btoa('Hello'),
    };

    var propertySeed = 0x12345678;
    function nextProperty() {
      propertySeed = (Math.imul(propertySeed, 1664525) + 1013904223) >>> 0;
      return propertySeed;
    }
    var propertySchemes = ['http', 'https'];
    var propertyHosts = ['example.test', 'sub.example.test', '127.0.0.1', '[2001:db8::1]'];
    var propertyPaths = ['/a', '/a/b', '/a%20b', '/caf%C3%A9', '/x/../y'];
    var propertyQueries = ['', '?a=1', '?a=two+words', '?x=%E2%9C%93'];
    var propertyHashes = ['', '#top', '#a%20b'];
    var propertyNames = ['a', 'b', 'sp ace', 'é', 'k&'];
    var propertyValues = ['alpha', 'two words', 'x+y', 'é', '😀', '&=', '100%', ''];
    var relativeRefs = ['child', '../up', '?q=2', '#frag', '//cdn.example.test/x'];
    out.properties = { url: [], searchParams: [] };
    for (var pi = 0; pi < 64; pi++) {
      var scheme = propertySchemes[nextProperty() % propertySchemes.length];
      var host = propertyHosts[nextProperty() % propertyHosts.length];
      var pathname = propertyPaths[nextProperty() % propertyPaths.length];
      var search = propertyQueries[nextProperty() % propertyQueries.length];
      var hash = propertyHashes[nextProperty() % propertyHashes.length];
      var absolute = new URL(scheme + '://' + host + pathname + search + hash);
      var relative = new URL(relativeRefs[nextProperty() % relativeRefs.length], absolute);
      out.properties.url.push({
        href: absolute.href,
        origin: absolute.origin,
        host: absolute.host,
        pathname: absolute.pathname,
        search: absolute.search,
        hash: absolute.hash,
        relative: relative.href,
      });

      var pairs = [];
      var pairCount = 1 + (nextProperty() % 4);
      for (var pj = 0; pj < pairCount; pj++) {
        pairs.push([
          propertyNames[nextProperty() % propertyNames.length],
          propertyValues[nextProperty() % propertyValues.length],
        ]);
      }
      var propertyParams = new URLSearchParams(pairs);
      propertyParams.append('a', propertyValues[nextProperty() % propertyValues.length]);
      propertyParams.delete('b');
      propertyParams.sort();
      var roundtrippedParams = new URLSearchParams(propertyParams.toString());
      out.properties.searchParams.push({
        string: propertyParams.toString(),
        size: propertyParams.size,
        entries: Array.from(propertyParams.entries()),
        roundtrip: Array.from(roundtrippedParams.entries()),
      });
    }

    var controller = new AbortController();
    var events = [];
    controller.signal.onabort = function (event) {
      events.push('onabort:' + event.type);
    };
    controller.signal.addEventListener('abort', function (event) {
      events.push('listener:' + event.type + ':' + (event.target === controller.signal));
    });
    controller.abort('custom-reason');
    var thrown = null;
    try {
      controller.signal.throwIfAborted();
    } catch (err) {
      thrown = err;
    }
    var defaultController = new AbortController();
    defaultController.abort();
    var preAborted = AbortSignal.abort('already-stopped');
    var combinedSource = new AbortController();
    var combined = AbortSignal.any([combinedSource.signal]);
    var combinedFired = false;
    combined.addEventListener('abort', function () {
      combinedFired = true;
    });
    combinedSource.abort('combined-reason');
    out.abort = {
      aborted: controller.signal.aborted,
      reason: controller.signal.reason,
      thrown: thrown,
      events: events,
      defaultReasonName: defaultController.signal.reason.name,
      preAborted: preAborted.aborted ? preAborted.reason : null,
      combined: { aborted: combined.aborted, reason: combined.reason, fired: combinedFired },
      anyPreAborted: (function () {
        var live = AbortSignal.any([new AbortController().signal, preAborted]);
        return { aborted: live.aborted, reason: live.reason };
      })(),
    };

    var ts = new TransformStream({
      transform: function (chunk, streamController) {
        streamController.enqueue(String(chunk).toUpperCase());
      },
      flush: function (streamController) {
        streamController.enqueue('END');
      },
    });
    var writer = ts.writable.getWriter();
    var reading = collect(ts.readable);
    await writer.write('one');
    await writer.write('two');
    await writer.close();
    var transformed = await reading;

    var source = new ReadableStream({
      start: function (c) {
        c.enqueue('a');
        c.enqueue('b');
        c.close();
      },
    });
    var branches = source.tee();
    var both = await Promise.all([collect(branches[0]), collect(branches[1])]);

    var received = [];
    var sinkClosed = false;
    var sink = new WritableStream({
      write: function (chunk) {
        received.push(chunk);
      },
      close: function () {
        sinkClosed = true;
      },
    });
    await new ReadableStream({
      start: function (c) {
        c.enqueue(1);
        c.enqueue(2);
        c.close();
      },
    }).pipeTo(sink);

    var piped = await collect(
      new ReadableStream({
        start: function (c) {
          c.enqueue(1);
          c.enqueue(2);
          c.enqueue(3);
          c.close();
        },
      }).pipeThrough(
        new TransformStream({
          transform: function (chunk, streamController) {
            streamController.enqueue(chunk * 10);
          },
        })
      )
    );

    var encoderStream = new TextEncoderStream();
    var encoderWriter = encoderStream.writable.getWriter();
    var encoderReading = collect(encoderStream.readable);
    await encoderWriter.write('hi');
    await encoderWriter.write('é');
    await encoderWriter.close();
    var encodedChunks = await encoderReading;

    var decoderStream = new TextDecoderStream('utf-8');
    var decoderWriter = decoderStream.writable.getWriter();
    var decoderReading = collect(decoderStream.readable);
    await decoderWriter.write(new Uint8Array([0x41, 0xf0, 0x9f]));
    await decoderWriter.write(new Uint8Array([0x98, 0x80, 0x42]));
    await decoderWriter.close();
    var decodedText = (await decoderReading).join('');

    var pipeController = new AbortController();
    var sourceCancelReason = null;
    var sinkAbortReason = null;
    var pipeSource = new ReadableStream({
      cancel: function (reason) {
        sourceCancelReason = reason;
      },
    });
    var pipeSink = new WritableStream({
      abort: function (reason) {
        sinkAbortReason = reason;
      },
    });
    var piping = pipeSource.pipeTo(pipeSink, { signal: pipeController.signal });
    var pipeReason = new Error('pipe-stop');
    pipeController.abort(pipeReason);
    var pipeError = null;
    try {
      await piping;
    } catch (err) {
      pipeError = errName(err);
    }

    out.streams = {
      transformed: transformed,
      tee: both,
      pipeTo: { received: received, closed: sinkClosed },
      piped: piped,
      textEncoderBytes: bytesOf(encodedChunks),
      textDecoderText: decodedText,
      pipeAbort: {
        error: pipeError,
        sinkReason: sinkAbortReason === pipeReason ? 'same' : String(sinkAbortReason),
        sourceReason: sourceCancelReason === pipeReason ? 'same' : String(sourceCancelReason),
      },
    };

    return out;
  }

  async function runFetch() {
    var out = {};

    var headers = new Headers();
    headers.append('X-B', ' two ');
    headers.set('x-a', '1');
    headers.append('x-a', '2');
    var sequenceHeaders = new Headers([['x-z', 'z'], ['x-a', 'a']]);
    var copiedHeaders = new Headers(headers);
    copiedHeaders.delete('x-b');
    var cookies = new Headers();
    cookies.append('Set-Cookie', 'a=1');
    cookies.append('set-cookie', 'b=2');
    out.headers = {
      getA: headers.get('X-A'),
      getMissing: headers.get('missing'),
      entries: Array.from(headers.entries()),
      fromSequence: Array.from(sequenceHeaders.entries()),
      copied: Array.from(copiedHeaders.entries()),
      cookies: {
        get: cookies.get('set-cookie'),
        getSetCookie: cookies.getSetCookie(),
        entries: Array.from(cookies.entries()),
        copied: Array.from(new Headers(cookies).entries()),
      },
      invalidName: tryRun(function () {
        headers.get('bad name');
      }).error.name,
    };

    var propertyHeaderSeed = 0x9e3779b9;
    function nextHeaderProperty() {
      propertyHeaderSeed = (Math.imul(propertyHeaderSeed, 1103515245) + 12345) >>> 0;
      return propertyHeaderSeed;
    }
    var headerNames = ['X-One', 'x-two', 'Content-Type', 'set-cookie', 'x-Extra'];
    var headerValues = ['one', ' two ', 'three', '', 'a=b', 'Value,List'];
    out.properties = { headers: [] };
    for (var hi = 0; hi < 64; hi++) {
      var propertyHeaders = new Headers();
      var operations = [];
      for (var hs = 0; hs < 6; hs++) {
        var operation = ['append', 'set', 'delete'][nextHeaderProperty() % 3];
        var headerName = headerNames[nextHeaderProperty() % headerNames.length];
        if (operation === 'delete') {
          propertyHeaders.delete(headerName);
          operations.push({ op: operation, name: headerName });
        } else {
          var headerValue = headerValues[nextHeaderProperty() % headerValues.length];
          propertyHeaders[operation](headerName, headerValue);
          operations.push({ op: operation, name: headerName, value: headerValue });
        }
      }
      var probeName = headerNames[nextHeaderProperty() % headerNames.length];
      out.properties.headers.push({
        operations: operations,
        entries: Array.from(propertyHeaders.entries()),
        probe: propertyHeaders.get(probeName),
      });
    }

    var request = new Request('https://example.test/items?x=1', {
      method: 'post',
      headers: { 'X-Test': ' yes ' },
      body: 'hello',
      redirect: 'manual',
    });
    var requestText = await request.text();
    var jsonRequest = new Request('https://example.test/items', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ a: 1 }),
    });
    var requestJson = await jsonRequest.json();
    var cloneSource = new Request('https://example.test/clone', { method: 'POST', body: 'payload' });
    var cloneCopy = cloneSource.clone();
    var cloneTexts = await Promise.all([cloneSource.text(), cloneCopy.text()]);
    var bytesRequest = new Request('https://example.test/bytes', {
      method: 'POST',
      body: new Uint8Array([1, 2, 3, 4]),
    });
    var requestBytes = Array.from(await bytesRequest.bytes());
    var signalSource = new AbortController();
    var requestWithSignal = new Request('https://example.test/signal', { signal: signalSource.signal });
    signalSource.abort('stop');
    out.request = {
      url: request.url,
      method: request.method,
      redirect: request.redirect,
      contentType: request.headers.get('content-type'),
      testHeader: request.headers.get('x-test'),
      text: requestText,
      bodyUsed: request.bodyUsed,
      json: requestJson,
      clone: cloneTexts,
      bytes: requestBytes,
      signal: { aborted: requestWithSignal.signal.aborted, reason: requestWithSignal.signal.reason },
      getWithBody: tryRun(function () {
        new Request('https://example.test/', { method: 'GET', body: 'no' });
      }).error.name,
    };

    var response = new Response('hello', {
      status: 201,
      statusText: 'Created',
      headers: { 'X-Tag': ' one ' },
    });
    var responseText = await response.text();
    var jsonResponse = Response.json({ ok: true }, { status: 202 });
    var responseJson = await jsonResponse.json();
    var redirectResponse = Response.redirect('https://example.test/next', 307);
    var errorResponse = Response.error();
    var responseCloneSource = new Response('clone-body', { status: 202 });
    var responseClone = responseCloneSource.clone();
    var responseCloneTexts = await Promise.all([responseCloneSource.text(), responseClone.clone().text().catch(function (err) { return errName(err); })]);
    var bytesResponse = new Response(new Uint8Array([65, 66, 67]));
    var responseBytes = Array.from(await bytesResponse.bytes());
    var formResponse = new Response(new URLSearchParams([['k', 'v1'], ['k', 'v2']]));
    var formData = await formResponse.formData();
    var streamResponse = new Response(
      new ReadableStream({
        start: function (c) {
          c.enqueue(new TextEncoder().encode('stream'));
          c.close();
        },
      })
    );
    var streamText = await streamResponse.text();
    out.response = {
      status: response.status,
      statusText: response.statusText,
      ok: response.ok,
      type: response.type,
      header: response.headers.get('x-tag'),
      text: responseText,
      bodyUsed: response.bodyUsed,
      json: responseJson,
      jsonStatus: jsonResponse.status,
      jsonContentType: jsonResponse.headers.get('content-type'),
      redirect: {
        status: redirectResponse.status,
        location: redirectResponse.headers.get('location'),
        ok: redirectResponse.ok,
      },
      error: {
        status: errorResponse.status,
        type: errorResponse.type,
        ok: errorResponse.ok,
        body: errorResponse.body,
      },
      cloneSource: responseCloneTexts[0],
      cloneCopy: responseCloneTexts[1],
      bytes: responseBytes,
      formData: { k: formData.getAll('k') },
      streamText: streamText,
    };

    return out;
  }

  var api = { runRuntime: runRuntime, runFetch: runFetch };
  if (root) root.__WEB_COMPAT_CONTRACT__ = api;
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
})(typeof globalThis !== 'undefined' ? globalThis : this);
