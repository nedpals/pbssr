import { mountReact } from '@nedpals/pbssr/react';
import { App } from './App';
import { BASE_PATH, resolveDoc } from './lib/docs';
import './styles.css';

mountReact(() => {
  const { doc, route } = resolveDoc(window.location.pathname, BASE_PATH);
  return <App doc={doc} route={route} />;
});
