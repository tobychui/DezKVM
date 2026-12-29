/*
    file-text.js — the file viewer for everything that is a text

    Texts are loaded in parts of 1 MB, because a log can be as large as the
    drive. Colours are only made for what is near the visible lines.
*/
import { h, show, setText, store, formatBytes, copyText, toast, toastError } from './util.js';
import { icon } from './icons.js';
import { languageOf, languageTitle, hasColours, colourLine, colourNodes } from './highlight.js';
import { renderMarkdown } from './markdown.js';
import { openTable } from './file-table.js';

const FIRST = 64 << 10; // enough to see whether it is a text
const PART = 1 << 20;
const BLOCK = 100;      // lines
const ENCODINGS = [['utf-8', 'UTF-8'], ['utf-16le', 'UTF-16 LE'], ['utf-16be', 'UTF-16 BE'], ['windows-1252', 'Western'], ['windows-1251', 'Cyrillic'],
    ['big5', 'Chinese Big5'], ['gb18030', 'Chinese GB'], ['shift_jis', 'Japanese'], ['euc-kr', 'Korean']];

/* ----------------------------------------------------------- loading */

class TextFile {
    constructor(url, signal) {
        Object.assign(this, { url, signal, parts: [], from: 0, to: 0, total: 0, tag: null, encoding: '' });
    }

    get whole() { return this.from === 0 && this.to >= this.total; }

    async fetch(from, count) {
        let resp;
        try {
            resp = await fetch(this.url, { headers: { Range: 'bytes=' + from + '-' + (from + count - 1) }, signal: this.signal });
        } catch (err) {
            if (err.name === 'AbortError') throw err;
            throw new Error('The host cannot be reached.');
        }
        if (resp.status === 401) { window.top.location.href = '/login.html'; throw new Error('Please log in again.'); }
        if (!resp.ok) throw new Error((await resp.text()).trim() || 'The host answered with error ' + resp.status + '.');
        const tag = resp.headers.get('ETag');
        if (this.tag && tag !== this.tag) throw new Error('The file has changed. Close it and open it again.');
        this.tag = tag;
        const bytes = new Uint8Array(await resp.arrayBuffer());
        const range = /\/(\d+)$/.exec(resp.headers.get('Content-Range') || '');
        this.total = range ? Number(range[1]) : bytes.length;
        return bytes;
    }

    // Reads on, and returns the new text
    async more(count = PART) {
        const bytes = await this.fetch(this.to, count);
        if (!this.parts.length) {
            this.encoding = guessEncoding(bytes, bytes.length >= this.total);
            this.decoder = new TextDecoder(this.encoding);
        }
        this.parts.push(bytes);
        this.to += bytes.length;
        return this.decoder.decode(bytes, { stream: this.to < this.total });
    }

    // The first part was only large enough to see whether it is a text
    async settle() {
        if (!this.whole) this.parts.push(await this.fetch(this.to, PART - this.to));
        const start = new Uint8Array(await new Blob(this.parts).arrayBuffer());
        Object.assign(this, { parts: [start], to: start.length, encoding: guessEncoding(start, start.length >= this.total) });
        return this.decoded();
    }

    // Leaves everything out but the last part
    async end() {
        const from = Math.max(0, Math.ceil((this.total - PART) / 2) * 2), bytes = await this.fetch(from, PART + 1);
        Object.assign(this, { parts: [bytes], from, to: from + bytes.length });
        return this.decoded();
    }

    decoded() {
        this.decoder = new TextDecoder(this.encoding);
        const text = this.parts.map((part, i) => this.decoder.decode(part, { stream: i < this.parts.length - 1 || this.to < this.total })).join('');
        return this.from ? text.slice(text.indexOf('\n') + 1) : text; // the first line may be cut
    }
}

export function guessEncoding(bytes, whole) {
    if (bytes[0] === 0xff && bytes[1] === 0xfe) return 'utf-16le';
    if (bytes[0] === 0xfe && bytes[1] === 0xff) return 'utf-16be';
    // Windows writes UTF-16 without a mark too: every other byte is 0 then
    const sample = bytes.subarray(0, 2000), zeros = [0, 0];
    sample.forEach((b, i) => { if (!b) zeros[i & 1]++; });
    if (zeros[1] > sample.length / 4 && zeros[0] < zeros[1] / 20) return 'utf-16le';
    if (zeros[0] > sample.length / 4 && zeros[1] < zeros[0] / 20) return 'utf-16be';
    try {
        new TextDecoder('utf-8', { fatal: true }).decode(bytes, { stream: !whole });
        return 'utf-8';
    } catch {
        return 'windows-1252';
    }
}

// Programs and pictures have signs in them that no text has
function isText(bytes) {
    if (guessEncoding(bytes, false).startsWith('utf-16')) return true;
    let odd = 0;
    for (const b of bytes) {
        if (b === 0) return false;
        if (b < 32 && b !== 9 && b !== 10 && b !== 13 && b !== 12 && b !== 27) odd++;
    }
    return odd <= bytes.length / 500;
}

/* ------------------------------------------------------ the text view */

// How many signs wide the line is, about
function widthOf(line) {
    if (line.length > 20000) return line.length;
    let width = line.length;
    for (let i = 0; i < line.length; i++) {
        const code = line.charCodeAt(i);
        if (code === 9) width += 3;
        else if (code >= 0x1100 && code < 0xd800) width++;
    }
    return width;
}

class CodeView {
    constructor(language, numbers = true) {
        this.language = language;
        this.lines = [];
        this.blocks = [];
        this.rest = '';
        this.widest = 0;
        this.inner = h('div', { class: 'fv-lines' });
        this.el = h('div', { class: 'fv-code' + (numbers ? '' : ' fv-plain'), tabindex: '0' }, this.inner);
        this.near = new IntersectionObserver(entries => { for (const e of entries) if (e.isIntersecting) this.colour(this.blocks.indexOf(e.target)); },
            { root: this.el, rootMargin: '800px 0px' });
    }

    wrap(on) { this.el.classList.toggle('fv-wrap', on); }

    // last: there is no more, so the last line is complete
    add(text, last) {
        const lines = (this.rest + text).split(/\r\n|\n|\r(?!$)/);
        this.rest = last || lines.length === 1 ? '' : lines.pop();
        if (last && lines.length > 1 && lines[lines.length - 1] === '') lines.pop();
        const from = this.lines.length;
        for (const line of lines) { this.lines.push(line); this.widest = Math.max(this.widest, line.length > this.widest / 2 ? widthOf(line) : 0); }
        this.inner.style.setProperty('--wide', this.widest + 2);
        this.inner.style.setProperty('--digits', String(this.lines.length).length);
        // The last block may have room for some of the new lines
        for (let i = Math.floor(from / BLOCK); i * BLOCK < this.lines.length; i++) this.block(i);
    }

    block(i) {
        const old = this.blocks[i], lines = this.lines.slice(i * BLOCK, (i + 1) * BLOCK);
        const el = h('div', { class: 'fv-block' }, lines.map((line, n) => h('div', { 'data-n': String(i * BLOCK + n + 1) }, line || h('br'))));
        el.style.setProperty('--n', lines.length);
        if (old) { this.near.unobserve(old); old.replaceWith(el); } else this.inner.append(el);
        this.blocks[i] = el;
        if (hasColours(this.language)) this.near.observe(el);
    }

    // What a block looks like depends on the lines before it
    colour(i) {
        const el = this.blocks[i];
        if (!el) return;
        this.near.unobserve(el);
        this.states ??= [undefined];
        while (this.states.length <= i) {
            const n = this.states.length - 1;
            let state = this.states[n];
            for (const line of this.lines.slice(n * BLOCK, (n + 1) * BLOCK)) ({ state } = colourLine(this.language, line, state));
            this.states.push(state);
        }
        let state = this.states[i];
        for (const row of el.children) {
            const line = this.lines[Number(row.dataset.n) - 1], done = colourLine(this.language, line, state);
            state = done.state;
            if (line && done.parts.some(part => part[0])) row.replaceChildren(...colourNodes(done.parts));
        }
    }
}

/* ------------------------------------------------------ in the viewer */

export async function openText(viewer, extension) {
    const { file, path, turn } = viewer, { signal } = viewer.ended;
    const gone = () => signal.aborted || viewer.turn !== turn;
    const source = new TextFile(viewer.url, signal);
    let text;
    try {
        await source.more(FIRST);
        if (gone()) return;
        if (!source.total) { viewer.message('This file is empty', ''); return; }
        if (!isText(source.parts[0])) {
            viewer.unknown('This type of file cannot be shown here', 'Save it to open it with a program.');
            return;
        }
        text = await source.settle();
    } catch (err) {
        if (!gone()) viewer.unreadable(err.message);
        return;
    }
    if (gone()) return;
    const language = languageOf(file.name, text);
    let view = null; // of the text, if it is that what is shown now
    let table = null;

    const isTable = language === 'table', isDocument = language === 'markdown', isPicture = extension === 'svg';
    const summary = h('span'), partly = h('span', { class: 'fv-partly' });
    const encoding = h('select', { title: 'Encoding of the text', 'aria-label': 'Encoding of the text', onchange: () => {
        source.encoding = encoding.value;
        text = source.decoded();
        again();
    } }, ENCODINGS.map(([id, name]) => h('option', { value: id }, name)));
    const moreButton = h('button', { class: 'fv-text-btn', type: 'button', onclick: () => load(() => source.more()) }, 'Next 1 MB');
    const endButton = h('button', { class: 'fv-text-btn', type: 'button', onclick: () => load(() => source.end(), true) }, 'The end');

    function footer() {
        const lines = view ? view.lines.length.toLocaleString('en') + (view.lines.length === 1 ? ' line' : ' lines') : '';
        setText(summary, [table ? table.about() : lines, table ? '' : languageTitle(language)].filter(Boolean).join(' · '));
        encoding.value = source.encoding;
        setText(partly, source.whole ? '' : source.from ? 'The last ' + formatBytes(source.to - source.from) + ' of ' + formatBytes(source.total)
            : 'The first ' + formatBytes(source.to) + ' of ' + formatBytes(source.total));
        show(moreButton, source.to < source.total);
        show(endButton, !source.whole && !source.from && source.to < source.total && !isDocument && !isTable);
        viewer.foot.replaceChildren(summary, encoding, partly, moreButton, endButton);
        show(viewer.foot, true);
    }

    // Reads another part
    async function load(read, instead) {
        for (const button of [moreButton, endButton]) button.disabled = true;
        try {
            const part = await read();
            if (signal.aborted) return;
            text = instead ? part : text + part;
            if (view && !instead) { view.add(part, source.whole); footer(); } else again();
            if (instead && view) view.el.scrollTop = view.el.scrollHeight;
        } catch (err) {
            if (!signal.aborted) toastError(err);
        }
        for (const button of [moreButton, endButton]) button.disabled = false;
    }

    // Which way it is shown now, for showing it once more
    let current = null;
    const again = () => { viewer.body.replaceChildren(); viewer.tools.replaceChildren(); current(); };
    const way = run => function go() { current = go; view = table = null; run(); footer(); };

    const lines = shown => {
        view = new CodeView(language, !source.from);
        view.add(shown, source.whole || shown !== text);
        const wrapping = store.get('dezkvm.ft.wrap', String(!hasColours(language) || isDocument || language === 'log')) === 'true';
        view.wrap(wrapping);
        const wrap = h('button', { class: 'fv-text-btn', type: 'button', 'aria-pressed': String(wrapping), title: 'Break long lines', onclick: () => {
            const on = wrap.getAttribute('aria-pressed') !== 'true';
            wrap.setAttribute('aria-pressed', on);
            store.set('dezkvm.ft.wrap', on);
            view.wrap(on);
        } }, icon('text', 15), 'Wrap');
        viewer.tools.append(wrap, copyButton(() => shown === text ? text : shown, () => source.whole));
        viewer.body.append(view.el);
        view.el.focus({ preventScroll: true });
    };

    const plainly = way(() => lines(text));
    const ways = [];
    let first;
    if (isDocument) ways.push(['page', 'Document', way(() => viewer.body.append(documentView(viewer, text, path)))]);
    if (isTable) {
        const tables = openTable(viewer, () => ({ text, extension, whole: source.whole }), t => { table = t; });
        ways.push(['table', 'Table', way(tables.table)], ['chart', 'Chart', way(tables.chart)]);
        first = tables.first;
    }
    if (language === 'json' && source.whole && text.length < 4 * PART && /[^\n]{300}/.test(text)) ways.push(['pretty', 'Formatted', way(() => lines(formatJSON(text)))]);
    ways.push(['source', isPicture ? 'Source' : ways.length ? 'Text' : '', plainly]);
    if (isPicture) plainly();
    else viewer.offer(ways, first);
    if (isPicture) show(viewer.bar, true);
}

const copyButton = (text, whole) => h('button', { class: 'fv-text-btn', type: 'button', onclick: async () => {
    try {
        await copyText(text());
        toast(whole() ? 'Copied' : 'Copied what is loaded of the file', 'success');
    } catch (err) { toastError(err); }
} }, icon('clipboard', 15), 'Copy');

function documentView(viewer, text, path) {
    const folder = path.slice(0, path.lastIndexOf('/'));
    // Links are written as seen from the folder of the document
    const absolute = to => {
        const out = [];
        for (const step of ((to.startsWith('/') ? '' : folder + '/') + to).split('/')) {
            if (step === '..') out.pop();
            else if (step && step !== '.') out.push(step);
        }
        return '/' + out.join('/') + (to.endsWith('/') && out.length ? '/' : '');
    };
    const page = renderMarkdown(text.replace(/\r\n?/g, '\n'), {
        picture: to => viewer.address(absolute(to)),
        follow: to => viewer.follow(absolute(to)).catch(toastError)
    });
    return h('div', { class: 'fv-page', tabindex: '0' }, page);
}

// Puts in line breaks and leaves everything else as it is. JSON.parse() would
// change long numbers.
function formatJSON(text) {
    const out = [];
    let depth = 0, before = '';
    const line = () => out.push('\n' + '  '.repeat(Math.max(0, depth)));
    for (const [token] of text.matchAll(/"(?:\\.|[^"\\])*"?|[{}[\],:]|[^\s{}[\],:"]+/g)) {
        if (token === '}' || token === ']') {
            depth--;
            if (before !== '{' && before !== '[') line();
        } else if (before === '{' || before === '[' || before === ',') {
            line();
        }
        out.push(token === ':' ? ': ' : token);
        if (token === '{' || token === '[') depth++;
        before = token;
    }
    return out.join('').trimStart();
}
