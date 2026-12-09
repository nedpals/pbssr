if (typeof Intl === 'undefined') {
  const MONTHS_SHORT = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
  const MONTHS_LONG = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
  const WEEKDAYS_SHORT = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
  const WEEKDAYS_LONG = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
  const normLocale = (loc) => {
    if (Array.isArray(loc)) return loc[0] || 'en-US';
    return typeof loc === 'string' && loc ? loc : 'en-US';
  };
  class DateTimeFormat {
    constructor(locale, options) {
      this._locale = normLocale(locale);
      this._options = options || {};
    }
    format(date) {
      const d = date instanceof Date ? date : new Date(date === undefined ? Date.now() : date);
      if (Number.isNaN(d.getTime())) return 'Invalid Date';
      const opts = this._options;
      if (opts.hour !== undefined || opts.minute !== undefined) {
        let h = d.getHours();
        const m = String(d.getMinutes()).padStart(2, '0');
        const ampm = h >= 12 ? 'PM' : 'AM';
        h = h % 12 || 12;
        return h + ':' + m + ' ' + ampm;
      }
      const parts = [];
      if (opts.weekday) {
        parts.push((opts.weekday === 'short' ? WEEKDAYS_SHORT : WEEKDAYS_LONG)[d.getDay()]);
      }
      if (opts.month) {
        const idx = d.getMonth();
        const m = opts.month === 'short' ? MONTHS_SHORT[idx] : opts.month === 'long' ? MONTHS_LONG[idx] : String(idx + 1);
        const day = opts.day !== undefined ? ' ' + d.getDate() : '';
        parts.push(m + day);
      } else if (opts.day !== undefined) {
        parts.push(String(d.getDate()));
      }
      if (opts.year !== undefined) {
        parts.push(String(d.getFullYear()));
      }
      if (parts.length > 0) return parts.join(', ');
      return MONTHS_SHORT[d.getMonth()] + ' ' + d.getDate() + ', ' + d.getFullYear();
    }
    formatToParts(date) {
      return [{ type: 'literal', value: this.format(date) }];
    }
    resolvedOptions() {
      return { locale: this._locale, calendar: 'gregory', numberingSystem: 'latn', timeZone: 'UTC', ...this._options };
    }
    static supportedLocalesOf(locales) {
      return Array.isArray(locales) ? locales : locales ? [locales] : [];
    }
  }
  class NumberFormat {
    constructor(locale, options) {
      this._locale = normLocale(locale);
      this._options = options || {};
    }
    format(n) {
      const num = Number(n);
      if (!Number.isFinite(num)) return String(num);
      if (this._options.style === 'percent') return Math.round(num * 100) + '%';
      return String(num);
    }
    formatToParts(n) {
      return [{ type: 'integer', value: this.format(n) }];
    }
    resolvedOptions() {
      return { locale: this._locale, numberingSystem: 'latn', style: 'decimal', ...this._options };
    }
    static supportedLocalesOf(locales) {
      return Array.isArray(locales) ? locales : locales ? [locales] : [];
    }
  }
  class Collator {
    constructor(locale, options) {
      this._locale = normLocale(locale);
      this._options = options || {};
    }
    compare(a, b) {
      const sa = String(a);
      const sb = String(b);
      return sa < sb ? -1 : sa > sb ? 1 : 0;
    }
    resolvedOptions() {
      return { locale: this._locale, usage: 'sort', sensitivity: 'variant', ...this._options };
    }
    static supportedLocalesOf(locales) {
      return Array.isArray(locales) ? locales : locales ? [locales] : [];
    }
  }
  class PluralRules {
    constructor(locale, options) {
      this._locale = normLocale(locale);
      this._options = options || {};
    }
    select(n) {
      return Number(n) === 1 ? 'one' : 'other';
    }
    resolvedOptions() {
      return { locale: this._locale, type: 'cardinal', pluralCategories: ['one', 'other'], ...this._options };
    }
    static supportedLocalesOf(locales) {
      return Array.isArray(locales) ? locales : locales ? [locales] : [];
    }
  }
  class ListFormat {
    constructor(locale, options) {
      this._locale = normLocale(locale);
      this._options = options || {};
    }
    format(list) {
      const arr = Array.from(list || [], String);
      if (arr.length <= 1) return arr[0] || '';
      if (arr.length === 2) return arr[0] + ' and ' + arr[1];
      return arr.slice(0, -1).join(', ') + ', and ' + arr[arr.length - 1];
    }
    resolvedOptions() {
      return { locale: this._locale, type: 'conjunction', style: 'long', ...this._options };
    }
    static supportedLocalesOf(locales) {
      return Array.isArray(locales) ? locales : locales ? [locales] : [];
    }
  }
  class Locale {
    constructor(tag) {
      this.baseName = normLocale(tag);
      const [lang, region] = this.baseName.split('-');
      this.language = lang || 'en';
      this.script = undefined;
      this.region = region;
    }
    maximize() {
      return this;
    }
    minimize() {
      return this;
    }
    getTextInfo() {
      return { direction: 'ltr' };
    }
    toString() {
      return this.baseName;
    }
  }
  globalThis.Intl = {
    DateTimeFormat,
    NumberFormat,
    Collator,
    PluralRules,
    ListFormat,
    Locale,
    getCanonicalLocales(locales) {
      return Array.isArray(locales) ? locales.map(String) : locales ? [String(locales)] : [];
    },
  };
}
