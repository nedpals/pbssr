import { mountDocument } from '../../../js/client.js';

const target = globalThis as typeof globalThis & {
  __PBSSR_MOUNT_DOCUMENT__?: typeof mountDocument;
};

target.__PBSSR_MOUNT_DOCUMENT__ = mountDocument;
