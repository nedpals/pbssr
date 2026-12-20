import { mountReact } from '@nedpals/pbssr/react';
import './styles.css';
import { App } from './App';
import { parsePageData, type PageData } from './routes';

mountReact<PageData>((data) => <App data={data ?? null} />, { parse: parsePageData });
