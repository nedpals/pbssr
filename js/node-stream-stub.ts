/**
 * Fail-fast `node:stream` compatibility stub for Goja SSR bundles.
 *
 * Use this module only to satisfy dead `node:stream` barrel imports that are
 * never invoked at runtime (for example, libraries that select Web Streams
 * under `browser`/`worker` conditions while re-exporting Node stream helpers
 * from a shared barrel).
 *
 * Every runtime constructor, static helper, or function call throws an
 * explicit error with `code = "PBSSR_NODE_STREAM_UNSUPPORTED"`. If your bundle
 * actually executes Node streams at runtime, alias `node:stream` to upstream
 * `readable-stream` (plus its `buffer` and `events` dependencies) instead.
 */

export const NODE_STREAM_UNSUPPORTED_CODE = 'PBSSR_NODE_STREAM_UNSUPPORTED';

export interface NodeStreamUnsupportedError extends Error {
  code: typeof NODE_STREAM_UNSUPPORTED_CODE;
}

function unsupported(api: string): never {
  const error = new Error(
    `pbssr: "${api}" from "node:stream" is unavailable in the Goja SSR runtime. ` +
      'Use Web Streams (ReadableStream/TransformStream) or a Web-standard renderer; ' +
      'if runtime Node stream execution is required, alias "node:stream" to upstream "readable-stream" instead of this fail-fast stub.',
  ) as NodeStreamUnsupportedError;
  error.code = NODE_STREAM_UNSUPPORTED_CODE;
  throw error;
}

const INTERNAL_CTOR = Symbol('pbssr.nodeStreamStub');

export class Stream {
  constructor(...args: unknown[]) {
    if (args[0] === INTERNAL_CTOR) return;
    unsupported('Stream');
  }
}

export class Readable extends Stream {
  constructor(..._args: unknown[]) {
    super(INTERNAL_CTOR);
    unsupported('Readable');
  }

  static from(..._args: unknown[]): never {
    unsupported('Readable.from');
  }

  static fromWeb(..._args: unknown[]): never {
    unsupported('Readable.fromWeb');
  }

  static toWeb(..._args: unknown[]): never {
    unsupported('Readable.toWeb');
  }

  static isDisturbed(..._args: unknown[]): never {
    unsupported('Readable.isDisturbed');
  }

  static isErrored(..._args: unknown[]): never {
    unsupported('Readable.isErrored');
  }

  static isReadable(..._args: unknown[]): never {
    unsupported('Readable.isReadable');
  }
}

export class Writable extends Stream {
  constructor(..._args: unknown[]) {
    super(INTERNAL_CTOR);
    unsupported('Writable');
  }

  static fromWeb(..._args: unknown[]): never {
    unsupported('Writable.fromWeb');
  }

  static toWeb(..._args: unknown[]): never {
    unsupported('Writable.toWeb');
  }
}

export class Duplex extends Stream {
  constructor(...args: unknown[]) {
    super(INTERNAL_CTOR);
    if (args[0] === INTERNAL_CTOR) return;
    unsupported('Duplex');
  }

  static from(..._args: unknown[]): never {
    unsupported('Duplex.from');
  }

  static fromWeb(..._args: unknown[]): never {
    unsupported('Duplex.fromWeb');
  }

  static toWeb(..._args: unknown[]): never {
    unsupported('Duplex.toWeb');
  }
}

export class Transform extends Duplex {
  constructor(...args: unknown[]) {
    super(INTERNAL_CTOR);
    if (args[0] === INTERNAL_CTOR) return;
    unsupported('Transform');
  }
}

export class PassThrough extends Transform {
  constructor(..._args: unknown[]) {
    super(INTERNAL_CTOR);
    unsupported('PassThrough');
  }
}

export function pipeline(..._args: unknown[]): never {
  unsupported('pipeline');
}

export function finished(..._args: unknown[]): never {
  unsupported('finished');
}

export function compose(..._args: unknown[]): never {
  unsupported('compose');
}

export function addAbortSignal(..._args: unknown[]): never {
  unsupported('addAbortSignal');
}

export function destroy(..._args: unknown[]): never {
  unsupported('destroy');
}

const nodeStreamStub = {
  NODE_STREAM_UNSUPPORTED_CODE,
  Stream,
  Readable,
  Writable,
  Duplex,
  Transform,
  PassThrough,
  pipeline,
  finished,
  compose,
  addAbortSignal,
  destroy,
};

export default nodeStreamStub;
