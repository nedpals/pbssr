import React from 'react';
import { renderToString } from 'react-dom/server';

interface ApiPart {
  label: string;
}

function ProdApp({
  apiResults,
  manilaTime,
  nyTime,
  usdFormatted,
  eurFormatted,
  ordinalTwo,
  arabicDir,
  pathHash,
}: {
  apiResults: string[];
  manilaTime: string;
  nyTime: string;
  usdFormatted: string;
  eurFormatted: string;
  ordinalTwo: string;
  arabicDir: string;
  pathHash: string;
}) {
  return (
    <html lang="en" dir="ltr">
      <head>
        <meta charSet="utf-8" />
        <title>React 19 Production SSR</title>
      </head>
      <body>
        <main
          data-path-hash={pathHash}
          data-ordinal={ordinalTwo}
          data-ar-dir={arabicDir}
        >
          <ul data-parallel="true">
            {apiResults.map((item, i) => (
              <li key={i}>{item}</li>
            ))}
          </ul>
          <section data-intl="true">
            <p data-tz="Asia/Manila">{manilaTime}</p>
            <p data-tz="America/New_York">{nyTime}</p>
            <p data-currency="USD">{usdFormatted}</p>
            <p data-currency="EUR">{eurFormatted}</p>
            <p data-plural={ordinalTwo}>{ordinalTwo}</p>
            <p data-locale-dir={arabicDir}>{arabicDir}</p>
          </section>
        </main>
      </body>
    </html>
  );
}

export default {
  async fetch(request: Request, _ctx?: unknown): Promise<Response> {
    const url = new URL(request.url);

    const [resA, resB, resC] = await Promise.all([
      fetch('/api/a'),
      fetch('/api/b'),
      fetch('/api/c'),
    ]);
    if (!resA.ok || !resB.ok || !resC.ok) {
      return new Response(
        `Upstream API error: ${resA.status}/${resB.status}/${resC.status}`,
        { status: 502 }
      );
    }

    const [dataA, dataB, dataC] = await Promise.all([
      resA.json() as Promise<ApiPart>,
      resB.json() as Promise<ApiPart>,
      resC.json() as Promise<ApiPart>,
    ]);

    const fixedDate = new Date(Date.UTC(2026, 6, 15, 16, 30, 0));
    const dtOpts: Intl.DateTimeFormatOptions = {
      year: 'numeric',
      month: 'short',
      day: 'numeric',
      hour: 'numeric',
      minute: '2-digit',
      hour12: true,
    };

    const manilaTime = new Intl.DateTimeFormat('en-US', {
      ...dtOpts,
      timeZone: 'Asia/Manila',
    }).format(fixedDate);

    const nyTime = new Intl.DateTimeFormat('en-US', {
      ...dtOpts,
      timeZone: 'America/New_York',
    }).format(fixedDate);

    const usdFormatted = new Intl.NumberFormat('en-US', {
      style: 'currency',
      currency: 'USD',
    }).format(1234.5);

    const eurFormatted = new Intl.NumberFormat('de-DE', {
      style: 'currency',
      currency: 'EUR',
    }).format(1234.5);

    const ordinalTwo = new Intl.PluralRules('en', { type: 'ordinal' }).select(2);
    const arLocale = new Intl.Locale('ar-SA') as unknown as {
      getTextInfo(): { direction: string };
    };
    const arabicDir = arLocale.getTextInfo().direction;

    const digest = await crypto.subtle.digest(
      'SHA-256',
      new TextEncoder().encode(url.pathname)
    );
    const pathHash = Array.from(new Uint8Array(digest))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('');

    const html =
      '<!doctype html>' +
      renderToString(
        <ProdApp
          apiResults={[dataA.label, dataB.label, dataC.label]}
          manilaTime={manilaTime}
          nyTime={nyTime}
          usdFormatted={usdFormatted}
          eurFormatted={eurFormatted}
          ordinalTwo={ordinalTwo}
          arabicDir={arabicDir}
          pathHash={pathHash}
        />
      );

    return new Response(html, {
      status: 200,
      headers: {
        'content-type': 'text/html; charset=utf-8',
      },
    });
  },
};
