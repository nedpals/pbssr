import type { Plugin } from 'vite';
import { pbssr, type PbSsrPluginOptions } from './vite.js';

const streamStub = `
const unsupported = () => { throw new Error('pbssr: TanStack attempted to use Node streams; use the Web renderer'); };
export class Readable { constructor() { unsupported(); } static fromWeb() { unsupported(); } static toWeb() { unsupported(); } }
export class PassThrough { constructor() { unsupported(); } }
`;

/** PBSSR's Goja build with TanStack's unused Node stream fallback isolated. */
export function tanstackPbssr(options: PbSsrPluginOptions = {}): Plugin {
  return pbssr({
    ...options,
    clientStubs: { 'node:stream': streamStub, ...options.clientStubs },
  });
}
