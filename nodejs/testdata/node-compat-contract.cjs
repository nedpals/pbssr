// Portable contract for the declared pbssr/nodejs compatibility surface:
// Buffer (node:buffer), util.format (node:util), and selected node:url helpers.
(function initNodeCompatContract(root) {
  function run() {
    var BufferCtor = root.Buffer;
    var bufferModule = require('node:buffer');
    var util = require('node:util');
    var nodeUrl = require('node:url');
    if (bufferModule.Buffer !== BufferCtor) {
      throw new Error('node:buffer Buffer identity mismatch');
    }

    var encoded = BufferCtor.from('héllo 😀', 'utf8');
    var parsedUrl = new nodeUrl.URL('https://user:pass@example.test:8443/a/b?x=1#h');
    return {
      buffer: {
        isView: ArrayBuffer.isView(encoded),
        length: encoded.length,
        utf8: encoded.toString('utf8'),
        hex: BufferCtor.from([0, 1, 15, 16, 255]).toString('hex'),
        base64: encoded.toString('base64'),
        base64Roundtrip: BufferCtor.from(encoded.toString('base64'), 'base64').toString('utf8'),
        concat: BufferCtor.concat([BufferCtor.from('ab'), BufferCtor.from('cd')]).toString('hex'),
        rangeToString: BufferCtor.from('abcdef').toString('utf8', 1, 4),
        alloc: BufferCtor.alloc(4, 7).toString('hex'),
        write: (function () {
          var buf = BufferCtor.alloc(4);
          buf.write('ok');
          return buf.toString('hex');
        })(),
      },
      util: {
        formatValues: util.format('%s=%d %j', 'x', 3, { a: 1 }),
        formatPassthrough: util.format('plain', 'args'),
      },
      url: {
        domainToASCII: nodeUrl.domainToASCII('münchen.de'),
        domainToUnicode: nodeUrl.domainToUnicode('xn--mnchen-3ya.de'),
        parsed: {
          href: parsedUrl.href,
          protocol: parsedUrl.protocol,
          username: parsedUrl.username,
          password: parsedUrl.password,
          host: parsedUrl.host,
          hostname: parsedUrl.hostname,
          port: parsedUrl.port,
          pathname: parsedUrl.pathname,
          search: parsedUrl.search,
          hash: parsedUrl.hash,
          searchParams: parsedUrl.searchParams.toString(),
        },
      },
    };
  }

  var api = { run: run };
  if (root) root.__NODE_COMPAT_CONTRACT__ = api;
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
})(typeof globalThis !== 'undefined' ? globalThis : this);
