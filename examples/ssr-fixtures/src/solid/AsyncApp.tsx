import { createResource, createSignal, Suspense, type Component } from 'solid-js';
import type { SolidProps } from './App';

const AsyncApp: Component<SolidProps> = (props) => {
  const [count, setCount] = createSignal(props.initialCount);
  const [echo, setEcho] = createSignal('');
  const [message] = createResource(
    () => props.label,
    async (label) => {
      await new Promise<void>((resolve) => setTimeout(resolve, 15));
      return `async data for ${label}`;
    },
  );

  return (
    <main data-framework="solid" data-request-url={props.requestUrl} data-async="true">
      <h1>{props.label} async inside Goja</h1>
      <p id="ssr-content" data-initial-count={props.initialCount}>SSR content from {props.label}</p>
      <Suspense fallback={<p id="async-content">Loading async data...</p>}>
        <p id="async-content">{message()}</p>
      </Suspense>
      <button type="button" id="counter" onClick={() => setCount((value) => value + 1)}>
        Count: {count()}
      </button>
      <label for="echo-input">Echo input</label>
      <input
        id="echo-input"
        value={echo()}
        onInput={(event) => setEcho(event.currentTarget.value)}
      />
      <p id="echo-output">Echo: {echo()}</p>
    </main>
  );
};

export default AsyncApp;
