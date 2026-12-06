import {
  cloneElement,
  createElement,
  Fragment,
  isValidElement,
  StrictMode,
  useEffect,
  useRef,
  type ReactNode,
} from 'react';

function Commit({ children, onMounted }: { children: ReactNode; onMounted: () => void }) {
  const notified = useRef(false);
  useEffect(() => {
    if (!notified.current) {
      notified.current = true;
      onMounted();
    }
  }, [onMounted]);
  return createElement(Fragment, null, children);
}

export function observeCommit(node: ReactNode, onMounted?: () => void): ReactNode {
  if (!onMounted) return node;
  // Keep StrictMode at the root so effect replay and useId retain their semantics.
  if (isValidElement<{ children?: ReactNode }>(node) && node.type === StrictMode) {
    return cloneElement(
      node,
      undefined,
      createElement(Commit, { onMounted, children: node.props.children }),
    );
  }
  return createElement(Commit, { onMounted, children: node });
}
