package pbssr

import (
	"testing"
)

func TestIntlDateTimeFormat(t *testing.T) {
	runWebAPIScript(t, false, `
    const dtf = new Intl.DateTimeFormat('en-US', {
      timeZone: 'UTC',
      year: 'numeric',
      month: 'short',
      day: 'numeric',
      hour: 'numeric',
      minute: '2-digit',
      second: '2-digit',
      hour12: false,
    });
    if (!(dtf instanceof Intl.DateTimeFormat)) throw new Error('instanceof DateTimeFormat failed');

    // 2026-01-15T14:30:05Z (EST is UTC-5, Manila is UTC+8)
    const winter = new Date(Date.UTC(2026, 0, 15, 14, 30, 5));
    const utcOut = dtf.format(winter);
    const utcParts = dtf.formatToParts(winter);
    if (utcParts.map(p => p.value).join('') !== utcOut) {
      throw new Error('formatToParts join mismatch: ' + utcOut);
    }
    if (!utcOut.includes('14:30:05')) throw new Error('expected 14:30:05 UTC, got ' + utcOut);

    const manila = new Intl.DateTimeFormat('en-US', {
      timeZone: 'Asia/Manila',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    }).format(winter);
    if (manila !== '22:30') throw new Error('Asia/Manila expected 22:30, got ' + manila);

    // DST check: America/New_York winter (UTC-5) vs summer (UTC-4)
    const nyWinter = new Intl.DateTimeFormat('en-US', {
      timeZone: 'America/New_York',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
      timeZoneName: 'short',
    }).format(winter);
    if (!nyWinter.startsWith('09:30') || !nyWinter.includes('EST')) {
      throw new Error('NY winter expected 09:30 EST, got ' + nyWinter);
    }

    const summer = new Date(Date.UTC(2026, 6, 15, 14, 30, 5));
    const nySummer = new Intl.DateTimeFormat('en-US', {
      timeZone: 'America/New_York',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
      timeZoneName: 'short',
    }).format(summer);
    if (!nySummer.startsWith('10:30') || !nySummer.includes('EDT')) {
      throw new Error('NY summer expected 10:30 EDT, got ' + nySummer);
    }

    // dateStyle / timeStyle
    const styled = new Intl.DateTimeFormat('en-US', { dateStyle: 'medium', timeStyle: 'short', timeZone: 'UTC' });
    const styledStr = styled.format(winter);
    if (!styledStr.includes('Jan') || !styledStr.includes('2026')) {
      throw new Error('dateStyle/timeStyle mismatch: ' + styledStr);
    }
    if (styled.resolvedOptions().timeZone !== 'UTC') {
      throw new Error('resolvedOptions timeZone mismatch');
    }

    // Invalid timezone throws RangeError
    let tzErr = false;
    try { new Intl.DateTimeFormat('en-US', { timeZone: 'Mars/Olympus_Mons' }); }
    catch (e) { tzErr = e instanceof RangeError; }
    if (!tzErr) throw new Error('invalid timeZone should throw RangeError');

    if (Intl.DateTimeFormat.supportedLocalesOf(['en-US', 'ja-JP']).length !== 2) {
      throw new Error('supportedLocalesOf failed');
    }
`, nil)
}

func TestIntlNumberFormat(t *testing.T) {
	runWebAPIScript(t, false, `
    const nf = new Intl.NumberFormat('en-US');
    if (!(nf instanceof Intl.NumberFormat)) throw new Error('instanceof NumberFormat failed');
    if (nf.format(1234.56) !== '1,234.56') throw new Error('en-US decimal failed: ' + nf.format(1234.56));

    const parts = nf.formatToParts(1234.56);
    if (parts.map(p => p.value).join('') !== '1,234.56') {
      throw new Error('NumberFormat formatToParts join failed');
    }
    if (!parts.some(p => p.type === 'group' && p.value === ',') || !parts.some(p => p.type === 'decimal' && p.value === '.')) {
      throw new Error('NumberFormat parts types missing: ' + JSON.stringify(parts));
    }

    const usd = new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD' }).format(1234.56);
    if (usd !== '$1,234.56') throw new Error('en-US USD failed: ' + usd);

    const compact = new Intl.NumberFormat('en-US', { notation: 'compact' }).format(1500000);
    if (compact !== '1.5M') throw new Error('compact failed: ' + compact);

    const de = new Intl.NumberFormat('de-DE').format(1234.56);
    if (de !== '1.234,56') throw new Error('de-DE decimal failed: ' + de);

    const deEur = new Intl.NumberFormat('de-DE', { style: 'currency', currency: 'EUR' }).format(1234.56);
    if (deEur !== '1.234,56 €') throw new Error('de-DE EUR failed: ' + deEur);

    const jpy = new Intl.NumberFormat('ja-JP', { style: 'currency', currency: 'JPY' }).format(1234.56);
    if (jpy !== '¥1,235') throw new Error('ja-JP JPY failed: ' + jpy);

    const pct = new Intl.NumberFormat('en-US', { style: 'percent' }).format(0.42);
    if (pct !== '42%') throw new Error('percent failed: ' + pct);

    const noGrp = new Intl.NumberFormat('en-US', { useGrouping: false }).format(123456);
    if (noGrp !== '123456') throw new Error('useGrouping: false failed: ' + noGrp);

    let curErr = false;
    try { new Intl.NumberFormat('en-US', { style: 'currency' }); }
    catch (e) { curErr = e instanceof TypeError; }
    if (!curErr) throw new Error('currency style without currency should throw TypeError');
`, nil)
}

func TestIntlCollator(t *testing.T) {
	runWebAPIScript(t, false, `
    const baseCol = new Intl.Collator('en', { sensitivity: 'base' });
    if (!(baseCol instanceof Intl.Collator)) throw new Error('instanceof Collator failed');
    if (baseCol.compare('a', 'A') !== 0) throw new Error('base sensitivity should treat a == A');
    if (baseCol.compare('e', 'é') !== 0) throw new Error('base sensitivity should treat e == é');

    const varCol = new Intl.Collator('en', { sensitivity: 'variant' });
    if (varCol.compare('a', 'A') === 0) throw new Error('variant sensitivity should distinguish a vs A');

    const numCol = new Intl.Collator('en', { numeric: true });
    if (numCol.compare('2', '10') >= 0) throw new Error('numeric collator should sort 2 < 10');
    if (numCol.resolvedOptions().numeric !== true) throw new Error('resolvedOptions numeric failed');
`, nil)
}

func TestIntlPluralRules(t *testing.T) {
	runWebAPIScript(t, false, `
    const enCard = new Intl.PluralRules('en');
    if (!(enCard instanceof Intl.PluralRules)) throw new Error('instanceof PluralRules failed');
    if (enCard.select(1) !== 'one' || enCard.select(2) !== 'other' || enCard.select(0) !== 'other') {
      throw new Error('en cardinal failed');
    }

    const enOrd = new Intl.PluralRules('en', { type: 'ordinal' });
    if (enOrd.select(1) !== 'one' || enOrd.select(2) !== 'two' || enOrd.select(3) !== 'few' || enOrd.select(4) !== 'other') {
      throw new Error('en ordinal failed');
    }

    const ruCard = new Intl.PluralRules('ru');
    if (ruCard.select(1) !== 'one' || ruCard.select(2) !== 'few' || ruCard.select(5) !== 'many') {
      throw new Error('ru cardinal failed');
    }

    const arCard = new Intl.PluralRules('ar');
    if (arCard.select(0) !== 'zero' || arCard.select(1) !== 'one' || arCard.select(2) !== 'two' ||
        arCard.select(3) !== 'few' || arCard.select(11) !== 'many') {
      throw new Error('ar cardinal failed');
    }
`, nil)
}

func TestIntlListFormatAndLocale(t *testing.T) {
	runWebAPIScript(t, false, `
    const lfConj = new Intl.ListFormat('en', { style: 'long', type: 'conjunction' });
    if (!(lfConj instanceof Intl.ListFormat)) throw new Error('instanceof ListFormat failed');
    if (lfConj.format(['A', 'B', 'C']) !== 'A, B, and C') {
      throw new Error('ListFormat conjunction failed: ' + lfConj.format(['A', 'B', 'C']));
    }
    const lfParts = lfConj.formatToParts(['A', 'B']);
    if (lfParts.map(p => p.value).join('') !== 'A and B' || lfParts[1].type !== 'literal') {
      throw new Error('ListFormat formatToParts failed');
    }

    const lfDisj = new Intl.ListFormat('en', { type: 'disjunction' });
    if (lfDisj.format(['A', 'B', 'C']) !== 'A, B, or C') {
      throw new Error('ListFormat disjunction failed');
    }

    const zh = new Intl.Locale('zh-Hans-CN');
    if (!(zh instanceof Intl.Locale)) throw new Error('instanceof Locale failed');
    if (zh.language !== 'zh' || zh.script !== 'Hans' || zh.region !== 'CN' || zh.baseName !== 'zh-Hans-CN') {
      throw new Error('Locale zh-Hans-CN mismatch');
    }
    if (zh.minimize().toString() !== 'zh') {
      throw new Error('zh-Hans-CN minimize expected zh, got ' + zh.minimize().toString());
    }

    const ar = new Intl.Locale('ar-SA');
    if (ar.getTextInfo().direction !== 'rtl') throw new Error('ar-SA should be rtl');

    const en = new Intl.Locale('en-US');
    if (en.getTextInfo().direction !== 'ltr') throw new Error('en-US should be ltr');
    if (en.maximize().toString() !== 'en-Latn-US') {
      throw new Error('en-US maximize expected en-Latn-US, got ' + en.maximize().toString());
    }

    const canon = Intl.getCanonicalLocales(['en-us', 'EN-US', 'fr-fr']);
    if (canon.length !== 2 || canon[0] !== 'en-US' || canon[1] !== 'fr-FR') {
      throw new Error('getCanonicalLocales failed: ' + JSON.stringify(canon));
    }
`, nil)
}

func TestCryptoSubtleDigestAndHMAC(t *testing.T) {
	runWebAPIScript(t, false, `
    const toHex = (buf) => Array.from(new Uint8Array(buf)).map(b => b.toString(16).padStart(2, '0')).join('');
    const data = new TextEncoder().encode('abc');

    // Known test vectors for "abc"
    const sha1Hex = toHex(await crypto.subtle.digest('SHA-1', data));
    if (sha1Hex !== 'a9993e364706816aba3e25717850c26c9cd0d89d') {
      throw new Error('SHA-1 mismatch: ' + sha1Hex);
    }

    const sha256Hex = toHex(await crypto.subtle.digest({ name: 'sha-256' }, data));
    if (sha256Hex !== 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad') {
      throw new Error('SHA-256 mismatch: ' + sha256Hex);
    }

    const sha384Hex = toHex(await crypto.subtle.digest('SHA-384', data));
    if (sha384Hex !== 'cb00753f45a35e8bb5a03d699ac65007272c32ab0eded1631a8b605a43ff5bed8086072ba1e7cc2358baeca134c825a7') {
      throw new Error('SHA-384 mismatch: ' + sha384Hex);
    }

    const sha512Hex = toHex(await crypto.subtle.digest('SHA-512', data));
    if (sha512Hex !== 'ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a2192992a274fc1a836ba3c23a3feebbd454d4423643ce80e2a9ac94fa54ca49f') {
      throw new Error('SHA-512 mismatch: ' + sha512Hex);
    }

    // Unsupported algorithm rejects with DOMException NotSupportedError
    let unsupportedErr = null;
    try { await crypto.subtle.digest('MD5', data); } catch (e) { unsupportedErr = e; }
    if (!(unsupportedErr instanceof DOMException) || unsupportedErr.name !== 'NotSupportedError') {
      throw new Error('unsupported digest should reject with NotSupportedError DOMException');
    }

    // HMAC importKey -> sign -> verify
    const rawKey = new TextEncoder().encode('secret-key');
    const key = await crypto.subtle.importKey(
      'raw',
      rawKey,
      { name: 'HMAC', hash: 'SHA-256' },
      false,
      ['sign', 'verify']
    );
    if (key.type !== 'secret' || key.algorithm.name !== 'HMAC' || key.algorithm.hash.name !== 'SHA-256') {
      throw new Error('CryptoKey metadata mismatch');
    }

    const msg = new TextEncoder().encode('hello world');
    const sig = await crypto.subtle.sign('HMAC', key, msg);
    if (!(sig instanceof ArrayBuffer) || sig.byteLength !== 32) {
      throw new Error('HMAC signature length mismatch');
    }
    const valid = await crypto.subtle.verify('HMAC', key, sig, msg);
    if (valid !== true) throw new Error('HMAC verify expected true');

    const tampered = new Uint8Array(sig.slice(0));
    tampered[0] ^= 0xff;
    const invalid = await crypto.subtle.verify('HMAC', key, tampered, msg);
    if (invalid !== false) throw new Error('HMAC verify expected false on tampered signature');

    // Wrong key usage rejection
    const signOnlyKey = await crypto.subtle.importKey('raw', rawKey, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
    let usageErr = null;
    try { await crypto.subtle.verify('HMAC', signOnlyKey, sig, msg); } catch (e) { usageErr = e; }
    if (!(usageErr instanceof DOMException) || usageErr.name !== 'InvalidAccessError') {
      throw new Error('wrong usage should reject with InvalidAccessError');
    }
`, nil)
}

func TestPerformanceMarkAndMeasure(t *testing.T) {
	runWebAPIScript(t, false, `
    const m1 = performance.mark('start');
    const m2 = performance.mark('end');
    if (m1.entryType !== 'mark' || m1.name !== 'start' || m1.duration !== 0) {
      throw new Error('performance.mark mismatch');
    }
    const meas = performance.measure('total', 'start', 'end');
    if (meas.entryType !== 'measure' || meas.name !== 'total' || meas.duration < 0) {
      throw new Error('performance.measure mismatch');
    }

    const byName = performance.getEntriesByName('start', 'mark');
    if (byName.length !== 1 || byName[0].name !== 'start') {
      throw new Error('getEntriesByName failed');
    }
    if (performance.getEntriesByType('measure').length !== 1) {
      throw new Error('getEntriesByType measure failed');
    }

    performance.clearMarks('start');
    if (performance.getEntriesByName('start').length !== 0) {
      throw new Error('clearMarks(name) failed');
    }
    performance.clearMarks();
    performance.clearMeasures();
    if (performance.getEntriesByType('mark').length !== 0 || performance.getEntriesByType('measure').length !== 0) {
      throw new Error('clearMarks/clearMeasures failed');
    }

    // Bounded to 256 entries
    for (let i = 0; i < 300; i++) {
      performance.mark('m' + i);
    }
    if (performance.getEntriesByType('mark').length !== 256) {
      throw new Error('expected 256 bounded marks, got ' + performance.getEntriesByType('mark').length);
    }
`, nil)
}

func TestIntlNumericDateLocaleOrder(t *testing.T) {
	runWebAPIScript(t, false, `
 const date=new Date('2026-12-05T00:00:00Z');
 const cases={'en-US':'12/5/2026','en-GB':'05/12/2026','en-AU':'05/12/2026','en-CA':'2026-12-05','fil-PH':'12/5/2026','fr-FR':'05/12/2026','de-DE':'5.12.2026','ja-JP':'2026/12/5','zh-CN':'2026/12/5','ko-KR':'2026. 12. 5.'};
 for(const [locale,expected] of Object.entries(cases)){
  const fmt=new Intl.DateTimeFormat(locale,{timeZone:'UTC'});
  const actual=fmt.format(date);
  if(actual!==expected)throw new Error(locale+': '+actual+' expected '+expected);
  if(fmt.formatToParts(date).map(p=>p.value).join('')!==actual)throw new Error('parts mismatch');
 }
 `, nil)
}
