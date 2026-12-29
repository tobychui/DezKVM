/*
    util.js — small helpers of the page modules
*/

/* ------------------------------------------------------------ elements */

// h('button', { class: 'x', onclick: fn }, 'text', child) builds an element.
// Text is always set as text, never read as HTML.
export function h(tag, props, ...children) {
    const el = document.createElement(tag);
    for (const [key, value] of Object.entries(props || {})) {
        if (value === undefined || value === null || value === false) continue;
        if (key.startsWith('on')) el.addEventListener(key.slice(2), value);
        else if (key in el && typeof value !== 'string') el[key] = value;
        else el.setAttribute(key, value === true ? '' : value);
    }
    el.append(...children.flat(Infinity).filter(c => c !== undefined && c !== null && c !== false));
    return el;
}

// Only touches the page when the text is different
export function setText(el, text) {
    if (el.textContent !== text) el.textContent = text;
}

export function show(el, visible) {
    el.hidden = !visible;
}

/* ------------------------------------------------------------- numbers */

function scaled(value, base, units) {
    if (!(value >= 0)) return '–';
    let i = 0;
    while (value >= base && i < units.length - 1) { value /= base; i++; }
    return (i === 0 || value >= 100 ? Math.round(value) : value.toFixed(1)) + ' ' + units[i];
}
export const formatBytes = bytes => scaled(bytes, 1024, ['B', 'KB', 'MB', 'GB', 'TB']);
// Stays in one line: a line may end after a slash
export const formatSpeed = bytes => formatBytes(bytes).replace(' ', '\u00a0') + '/\u2060s';
export const formatBits = bits => scaled(bits, 1000, ['bps', 'Kbps', 'Mbps', 'Gbps']);

export function formatClock(ms) {
    const s = Math.max(0, Math.floor(ms / 1000));
    return [Math.floor(s / 3600), Math.floor(s / 60) % 60, s % 60].map(n => String(n).padStart(2, '0')).join(':');
}

export function fileStamp() {
    const now = new Date(), local = new Date(now - now.getTimezoneOffset() * 60000);
    return local.toISOString().slice(0, 19).replace(/[:T]/g, '-');
}

export const clamp = (value, min, max) => Math.max(min, Math.min(max, value));
export const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

/* ------------------------------------------------------------- browser */

// What this browser remembers. The names are those of the older pages.
export const store = {
    get: (key, fallback = '') => { try { return localStorage.getItem(key) ?? fallback; } catch { return fallback; } },
    set: (key, value) => { try { localStorage.setItem(key, String(value)); } catch { /* not allowed here */ } },
    flag: (key, fallback) => store.get(key, String(fallback)) === 'true'
};

export function randomID() {
    return crypto.randomUUID ? crypto.randomUUID() : Date.now().toString(36) + '-' + Math.random().toString(36).slice(2);
}

export async function copyText(text) {
    try {
        await navigator.clipboard.writeText(text);
    } catch {
        const area = h('textarea', { style: 'position:fixed;opacity:0' });
        area.value = text;
        document.body.append(area);
        area.select();
        const copied = document.execCommand('copy');
        area.remove();
        if (!copied) throw new Error('The browser does not allow access to the clipboard.');
    }
}

export function download(blob, name) {
    const link = h('a', { href: URL.createObjectURL(blob), download: name });
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(link.href), 10000);
}

/* ------------------------------------------------------------ messages */

// kind: '' | 'success' | 'warning' | 'error'
export function toast(text, kind = '', ms) {
    const safe = h('span', null, text).innerHTML;
    window.jQuery.toast({ class: kind, message: safe, duration: ms || (kind === 'error' ? 6000 : 3500) });
}
export const toastError = err => toast(err.message || String(err), 'error');

// A question with two buttons. Resolves to true for the action button.
export function confirmBox({ title, text, action, danger }) {
    return new Promise(resolve => {
        let answer = false;
        const box = h('div', { class: 'ui tiny modal', role: 'alertdialog', 'aria-label': title },
            h('div', { class: 'header' }, title),
            h('div', { class: 'content' }, text),
            h('div', { class: 'actions' },
                h('button', { class: 'ui basic button cancel' }, 'Cancel'),
                h('button', { class: 'ui ' + (danger ? 'red' : 'primary') + ' button approve' }, action)));
        openModal(box, {
            onApprove: () => { answer = true; },
            onHidden: () => { resolve(answer); setTimeout(() => box.remove()); }
        });
    });
}

// Opens a .ui.modal and gives the focus to it, and back afterwards. Escape
// closes it.
export function openModal(box, options = {}) {
    const before = document.activeElement;
    const onKey = e => {
        if (e.key === 'Escape' && options.closable !== false) { e.stopPropagation(); closeModal(box); }
    };
    document.body.append(box);
    window.jQuery(box).modal({
        ...options,
        onHidden() {
            document.removeEventListener('keydown', onKey, true);
            if (options.onHidden) options.onHidden();
            if (before && before.isConnected) before.focus({ preventScroll: true });
        }
    }).modal('show');
    document.addEventListener('keydown', onKey, true);
    if (before) before.blur();
    const first = box.querySelector('input:not([hidden]):not([type=checkbox]), select, textarea') ||
        box.querySelector('.primary') || box.querySelector('button');
    if (first) first.focus();
}
export const closeModal = box => window.jQuery(box).modal('hide');

/* --------------------------------------------------------------- forms */

// Runs action when the form is sent and shows its error in the form
export function submitting(form, action) {
    form.addEventListener('submit', async e => {
        e.preventDefault();
        const button = form.querySelector('button[type="submit"]'), error = form.querySelector('.mt-error');
        error.textContent = '';
        button.classList.add('loading');
        try { await action(form); } catch (err) { error.textContent = err.message; }
        button.classList.remove('loading');
    });
}

/* ------------------------------------------------------------- the API */

export class APIError extends Error {
    constructor(message, status) { super(message); this.status = status; }
}

// Sends a request to the host and returns the answer: parsed when it is JSON,
// as text otherwise. A plain object is sent as JSON.
export async function api(method, url, body, options = {}) {
    const headers = {};
    if (body !== undefined && !(body instanceof FormData) && !(body instanceof URLSearchParams)) {
        headers['Content-Type'] = 'application/json';
        body = JSON.stringify(body);
    }
    let resp;
    try {
        resp = await fetch(url, { method, headers, body, cache: 'no-store', ...options });
    } catch (err) {
        if (err.name === 'AbortError') throw err;
        throw new APIError('The host cannot be reached.', 0);
    }
    if (resp.status === 401) {
        window.location.href = '/login.html';
        throw new APIError('Please log in again.', 401);
    }
    const text = await resp.text();
    let answer = text;
    if ((resp.headers.get('Content-Type') || '').includes('json')) {
        try { answer = JSON.parse(text); } catch { /* keep the text */ }
    }
    if (!resp.ok) {
        const message = (answer && answer.error) || (typeof answer === 'string' && answer.trim());
        throw new APIError(message || 'Something went wrong (' + resp.status + ').', resp.status);
    }
    return answer;
}
