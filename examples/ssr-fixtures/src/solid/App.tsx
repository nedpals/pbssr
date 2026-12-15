import { createSignal, type Component } from 'solid-js';

export interface SolidProps {
  label: string;
  initialCount: number;
  requestUrl: string;
}

const App: Component<SolidProps> = (props) => {
  const [count, setCount] = createSignal(props.initialCount);
  const [echo, setEcho] = createSignal('');

  return (
    <main data-framework="solid" data-request-url={props.requestUrl}>
      <h1>{props.label} inside Goja</h1>
      <p id="ssr-content" data-initial-count={props.initialCount}>SSR content from {props.label}</p>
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

export default App;
