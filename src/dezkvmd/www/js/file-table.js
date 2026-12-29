/*
    file-table.js — the file viewer for CSV and TSV files

    Finds out how the file is written: what separates the columns, whether the
    first line has their names, and which of them are numbers or dates. The
    chart is in file-chart.js.
*/
import { h, setText, store } from './util.js';
import { icon } from './icons.js';
import { showChart, chartable } from './file-chart.js';

const STEP = 200;      // rows that are added to the page at once
const SAMPLE = 2000;   // rows that tell the kind of a column
const EMPTY = /^(?:|-|–|n\/?a|null|none|nan|#n\/a)$/i;
const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

/* ----------------------------------------------------------- reading */

export function parseRows(text, separator) {
    const rows = [];
    let row = [], at = 0;
    const size = text.length;
    while (at < size) {
        let cell = '';
        if (text[at] === '"') {
            for (;;) {
                const end = text.indexOf('"', at + 1);
                if (end < 0) { cell += text.slice(at + 1); at = size; break; }
                cell += text.slice(at + 1, end);
                if (text[end + 1] !== '"') { at = end + 1; break; }
                cell += '"';
                at = end + 1;
            }
        }
        const from = at;
        while (at < size && text[at] !== separator && text[at] !== '\n') at++;
        cell += text.slice(from, at);
        const ends = at >= size || text[at] === '\n';
        row.push(ends && cell.endsWith('\r') ? cell.slice(0, -1) : cell);
        if (ends) {
            if (row.length > 1 || row[0].trim()) rows.push(row);
            row = [];
        } else if (at === size - 1) {
            row.push(''); // the last line ends with a separator
            rows.push(row);
            row = [];
        }
        at++;
    }
    return rows;
}

// The sign that splits most of the first lines into equally many cells
function separatorOf(text, extension) {
    const start = text.slice(0, 20000);
    let best = extension === 'tsv' || extension === 'tab' ? '\t' : ',', most = 0;
    for (const sign of extension === 'tsv' ? ['\t', ','] : [',', ';', '\t', '|']) {
        const rows = parseRows(start, sign).slice(0, 30), counts = new Map();
        if (rows.length > 1 && start.length < text.length) rows.pop();
        for (const { length } of rows) if (length > 1) counts.set(length, (counts.get(length) || 0) + 1);
        const alike = Math.max(0, ...counts.values()) / Math.max(1, rows.length);
        if (alike > most + 0.05) { most = alike; best = sign; }
    }
    return best;
}

const NUMBER = /^[+-]?(?:\d{1,3}(?:,\d{3})+|\d+)?(?:\.\d+)?(?:e[+-]?\d+)?$/i;
const COMMA_NUMBER = /^[+-]?(?:\d{1,3}(?:[. ]\d{3})+|\d+)?(?:,\d+)?$/;

function numberOf(text, comma) {
    let s = text.trim().replace(/^([+-]?)\s*[$€£¥]\s*|\s*(?:[$€£¥%]|°[CF]?)$/g, '$1').replace(/[\u00a0\u202f]/g, ' ');
    if (!/\d/.test(s) || /^0\d/.test(s) || s.length > 25) return null; // 0123 is the name of something
    if (comma) {
        if (!COMMA_NUMBER.test(s)) return NUMBER.test(s) ? Number(s.replace(/,/g, '')) : null;
        return Number(s.replace(/[. ]/g, '').replace(',', '.'));
    }
    return NUMBER.test(s) ? Number(s.replace(/,/g, '')) : null;
}

const ISO = /^(\d{4})[-/.](\d{1,2})(?:[-/.](\d{1,2}))?(?:[T ]+(\d{1,2}):(\d\d)(?::(\d\d)(?:[.,](\d{1,3})\d*)?)?\s*(Z|[+-]\d\d:?\d\d)?)?$/i;
const LOCAL = /^(\d{1,2})[-/.](\d{1,2})[-/.](\d{4})(?:[T ,]+(\d{1,2}):(\d\d)(?::(\d\d))?\s*([ap]m)?)?$/i;

// monthFirst: 3/4/2026 is the 4th of March
function dateOf(text, monthFirst) {
    text = text.trim();
    let m = ISO.exec(text);
    if (m) {
        const [year, month, day, hour, minute, second, ms] = [m[1], m[2], m[3] || 1, m[4] || 0, m[5] || 0, m[6] || 0, (m[7] || '0').padEnd(3, '0')].map(Number);
        if (month < 1 || month > 12 || day < 1 || day > 31 || hour > 24) return null;
        if (!m[8]) return new Date(year, month - 1, day, hour, minute, second, ms).getTime();
        const zone = /^z$/i.test(m[8]) ? 0 : (m[8][0] === '-' ? -1 : 1) * (Number(m[8].slice(1, 3)) * 60 + Number(m[8].slice(-2)));
        return Date.UTC(year, month - 1, day, hour, minute, second, ms) - zone * 60000;
    }
    m = LOCAL.exec(text);
    if (!m) return null;
    const month = Number(m[monthFirst ? 1 : 2]), day = Number(m[monthFirst ? 2 : 1]);
    if (month < 1 || month > 12 || day < 1 || day > 31) return null;
    let hour = Number(m[4] || 0);
    if (m[7]) hour = hour % 12 + (/p/i.test(m[7]) ? 12 : 0);
    return new Date(Number(m[3]), month - 1, day, hour, Number(m[5] || 0), Number(m[6] || 0)).getTime();
}

/*
    { columns: [{ name, kind: 'number' | 'date' | 'text', values, integer }], rows }
    rows are the cells as they are written, values what they mean: a number,
    the time in ms or null. For a text there are none.
*/
export function readTable({ text, extension, whole }) {
    let separator = '';
    const told = /^sep=(.)\r?\n/.exec(text); // written by Excel
    if (told) { separator = told[1]; text = text.slice(told[0].length); }
    separator = separator || separatorOf(text, extension);
    const rows = parseRows(text, separator);
    if (!whole && rows.length > 2) rows.pop(); // it may be cut
    const width = rows.slice(0, SAMPLE).reduce((most, row) => Math.max(most, row.length), 0);
    const comma = separator !== ',' && rows.slice(0, SAMPLE).some(row => row.some(c => /^\s*[+-]?[\d. ]*\d,(?:\d{1,2}|\d{4,})\s*[%€$£]?\s*$/.test(c)));

    const first = rows[0] || [], isValue = c => numberOf(c, comma) !== null || dateOf(c, true) !== null || dateOf(c, false) !== null;
    const years = first.length > 1 && !isValue(first[0]) && first.slice(1).every(c => /^(?:19|20)\d\d$/.test(c.trim()));
    const named = rows.length > 1 && (years || (first.every(c => !isValue(c)) && first.some(c => c.trim())));
    const names = named ? rows.shift() : [];

    const columns = Array.from({ length: width }, (_, i) => {
        const name = (names[i] || '').trim() || 'Column ' + (i + 1);
        const cells = rows.slice(0, SAMPLE).map(row => (row[i] || '').trim()).filter(c => !EMPTY.test(c));
        const most = test => cells.length > 0 && cells.filter(test).length >= cells.length * 0.95;
        const column = { index: i, name, kind: 'text', values: null };
        // Days over 12 tell whether the month comes first
        const monthFirst = cells.some(c => LOCAL.test(c)) && (cells.some(c => Number((LOCAL.exec(c) || [])[2]) > 12) ||
            (!cells.some(c => Number((LOCAL.exec(c) || [])[1]) > 12) && !cells.some(c => /^\d+\./.test(c)) && /^en-us/i.test(navigator.language)));
        if (most(c => dateOf(c, monthFirst) !== null)) {
            column.kind = 'date';
            column.values = rows.map(row => dateOf(row[i] || '', monthFirst));
        } else if (most(c => numberOf(c, comma) !== null)) {
            column.kind = 'number';
            column.values = rows.map(row => numberOf(row[i] || '', comma));
            // Seconds or milliseconds since 1970
            const unit = cells.every(c => /^\d{10}(?:\.\d+)?$/.test(c)) ? 1000 : cells.every(c => /^\d{13}$/.test(c)) ? 1 : 0;
            if (unit && /time|date|epoch|stamp|^ts$/i.test(name)) { column.kind = 'date'; column.values = column.values.map(v => v === null ? null : v * unit); }
        }
        return column;
    });
    return { columns, rows };
}

/* ------------------------------------------------------ in the viewer */

// data() gives { text, extension, whole }, told(table) what the footer needs
export function openTable(viewer, data, told) {
    let from = null, table = null;
    const read = () => {
        const now = data();
        if (from !== now.text) { from = now.text; table = readTable(now); }
        told({ about: () => table.rows.length.toLocaleString('en') + (table.rows.length === 1 ? ' row' : ' rows') + ' · ' + table.columns.length + (table.columns.length === 1 ? ' column' : ' columns') });
        return table;
    };
    // Only what somebody chose is remembered, not what a file started with
    let last = '';
    const remember = way => { if (last && last !== way) store.set('dezkvm.ft.table', way); last = way; };
    return {
        table() { remember('table'); showRows(viewer, read()); },
        chart() { remember('chart'); showChart(viewer, read()); },
        first: store.get('dezkvm.ft.table') !== 'table' && chartable(read()) ? 'chart' : 'table'
    };
}

function showRows(viewer, table) {
    const { columns } = table;
    let sorted = null, down = false, order = table.rows.map((_, i) => i), shown = 0;
    const body = h('tbody'), end = h('div', { class: 'fv-table-end' }), none = h('p', { class: 'fv-none', hidden: true }, 'No row has this text.');
    const heads = columns.map(c => h('th', { class: c.kind === 'number' ? 'fv-number' : null, scope: 'col', 'aria-sort': 'none' },
        h('button', { type: 'button', title: 'Sort by ' + c.name, onclick: () => { down = sorted === c && !down; sorted = c; arrange(); } }, h('span', null, c.name), icon('down', 12))));
    const box = h('div', { class: 'fv-table', tabindex: '0' },
        h('table', null, h('thead', null, h('tr', null, h('th', { class: 'fv-row-number', 'aria-label': 'Row' }), heads)), body), none, end);

    const more = () => {
        const to = Math.min(order.length, shown + STEP), part = document.createDocumentFragment();
        for (; shown < to; shown++) {
            const row = table.rows[order[shown]];
            part.append(h('tr', null, h('td', { class: 'fv-row-number' }, String(order[shown] + 1)), columns.map(c => {
                const text = row[c.index] || '';
                return h('td', { class: c.kind === 'number' ? 'fv-number' : null, title: text.length > 40 ? text.slice(0, 2000) : null }, text.length > 300 ? text.slice(0, 300) + '…' : text);
            })));
        }
        body.append(part);
    };
    const near = new IntersectionObserver(entries => {
        if (!entries.some(e => e.isIntersecting) || shown >= order.length) return;
        more();
        near.unobserve(end); // or it would not tell again while the end stays in sight
        near.observe(end);
    }, { root: box, rootMargin: '600px' });

    const search = h('input', { type: 'search', placeholder: 'Find rows', 'aria-label': 'Find rows', oninput: () => arrange() });
    const found = h('span', { class: 'fv-found', role: 'status' });
    function arrange() {
        const words = search.value.toLowerCase().trim();
        order = table.rows.map((_, i) => i);
        if (words) order = order.filter(i => table.rows[i].some(c => c.toLowerCase().includes(words)));
        if (sorted) {
            const { values, index } = sorted, sign = down ? -1 : 1;
            // Rows without a value are always last
            order.sort((a, b) => {
                const [x, y] = values ? [values[a], values[b]] : [table.rows[a][index] || null, table.rows[b][index] || null];
                if (x === null || y === null) return (x === null) - (y === null) || a - b;
                return sign * (values ? x - y : collator.compare(x, y)) || a - b;
            });
        }
        heads.forEach((th, i) => th.setAttribute('aria-sort', columns[i] !== sorted ? 'none' : down ? 'descending' : 'ascending'));
        setText(found, words ? order.length.toLocaleString('en') + (order.length === 1 ? ' row' : ' rows') : '');
        none.hidden = order.length > 0;
        shown = 0;
        body.replaceChildren();
        box.scrollTop = 0;
        more();
    }
    viewer.tools.append(found, search);
    viewer.body.append(box);
    more();
    near.observe(end);
}
