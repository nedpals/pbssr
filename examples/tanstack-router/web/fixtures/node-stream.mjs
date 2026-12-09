import { PassThrough } from 'node:stream';

export async function fetch() {
  const stream = new PassThrough();
  const received = [];
  await new Promise((resolve, reject) => {
    stream.on('error', reject);
    stream.on('data', (chunk) => received.push(...chunk));
    stream.on('end', resolve);
    stream.end(Uint8Array.of(0, 127, 255));
  });
  if (received.join(',') !== '0,127,255') throw new Error('PassThrough changed the bytes');

  const destroyed = new PassThrough();
  await new Promise((resolve, reject) => {
    destroyed.on('error', reject);
    destroyed.on('close', resolve);
    destroyed.destroy();
  });
  if (!destroyed.destroyed) throw new Error('PassThrough was not destroyed');

  return new Response('Node stream smoke passed');
}
