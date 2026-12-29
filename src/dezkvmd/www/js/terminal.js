/*
    terminal.js — SSH terminals, each in a floating window

    The host opens the SSH connection (mod/terminal), xterm.js draws it. Each
    window has a websocket: binary messages are the text in both directions,
    JSON messages the commands. After a reload or a lost connection the window
    goes on with its session, the host keeps it for a minute.
*/
import { h, api, show, setText, copyText, confirmBox, toast, toastError } from './util.js';
import { FloatWindow } from './float.js';
import { account } from './ports.js';

const OPEN_WINDOWS = 'dezkvm.terminals'; // sessionStorage: survives a reload, not the browser tab
const RETRY_MS = 1500;
const GIVE_UP_MS = 60000;             // the host waits as long
const PASTE_CHUNK = 32 * 1024;
const CLOSE_TAKEN = 4001;

const FONT = '"Cascadia Mono", Consolas, Menlo, "DejaVu Sans Mono", "Liberation Mono", monospace';
const THEME = { background: '#0b0d10', foreground: '#d5d9df', cursor: '#d5d9df', selectionBackground: '#3b82f688' };

const STATES = {
    starting: ['busy', 'Connecting…'],
    ready: ['on', 'Connected'],
    lost: ['warn', 'Connection lost'],
    ended: ['', 'Ended']
};

const target = s => s.user + '@' + (s.host.includes(':') ? '[' + s.host + ']' : s.host) + (Number(s.port) === 22 ? '' : ':' + s.port);

// Loaded with the first terminal
let library = null;
function loadLibrary() {
    library = library || Promise.all([import('/vendor/xterm/xterm.mjs'), import('/vendor/xterm/addon-fit.mjs'), new Promise((resolve, reject) => {
        document.head.append(h('link', { rel: 'stylesheet', href: '/vendor/xterm/xterm.css', onload: resolve, onerror: reject }));
    })]).then(([xterm, fit]) => ({ XTerm: xterm.Terminal, Fit: fit.FitAddon }));
    library.catch(() => { library = null; });
    return library;
}

/* ------------------------------------------------------- one terminal */

class Terminal {
    // to: { host, port, user, old_algorithms } or { session, ... } to go on
    constructor(to, place) {
        this.to = to;
        this.title = target(to);
        this.session = to.session || '';
        this.muted = 0; // while old output is drawn again
        this.old = 0;
        this.screen = h('div', { class: 'v-term-screen' });
        this.note = h('div', { class: 'v-term-note', role: 'alert', hidden: true });
        this.size = h('span');
        this.window = new FloatWindow({
            title: this.title, symbol: 'terminal', kind: 'dark', place,
            onClose: () => this.askToClose(), onHide: () => terminals.onLeave(), onChange: changed
        });
        this.window.header.addEventListener('pointerup', e => { if (!e.target.closest('button')) this.focus(); });
        this.window.body.append(
            h('div', { class: 'v-term-page' }, this.screen, this.note),
            h('footer', { class: 'v-term-foot' }, this.size,
                h('button', { class: 'v-link', title: 'Forgets the lines above', onclick: () => { if (this.term) this.term.clear(); this.focus(); } }, 'Clear'),
                h('button', { class: 'v-link', onclick: () => this.copyAll() }, 'Copy all')));
        new ResizeObserver(() => this.fitIn()).observe(this.screen);
        this.setState('starting');
    }

    async start(focus) {
        try {
            const { XTerm, Fit } = await loadLibrary();
            this.term = new XTerm({ fontFamily: FONT, fontSize: 14, theme: THEME, cursorBlink: true, scrollback: 5000 });
            this.fit = new Fit();
        } catch {
            this.end('The terminal could not be loaded from the host.');
            return;
        }
        if (this.closed) { this.term.dispose(); return; }
        this.term.loadAddon(this.fit);
        this.term.onData(text => this.type(new TextEncoder().encode(text)));
        this.term.onBinary(text => this.type(Uint8Array.from(text, c => c.charCodeAt(0))));
        this.term.onResize(({ cols, rows }) => { this.drawSize(); this.send({ type: 'resize', cols, rows }); });
        this.term.attachCustomKeyEventHandler(e => this.onKey(e));
        this.connect();
        if (focus) this.focus();
    }

    connect() {
        this.fitIn();
        const socket = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/v1/terminal');
        socket.binaryType = 'arraybuffer';
        this.socket = socket;
        socket.addEventListener('open', () => {
            // Without a place on the screen the size is not known yet
            const size = this.opened ? { cols: this.term.cols, rows: this.term.rows } : {};
            this.send(this.session ? { type: 'resume', session: this.session, ...size }
                : { type: 'open', host: this.to.host, port: this.to.port, user: this.to.user, old_algorithms: !!this.to.old_algorithms, ...size });
        });
        socket.addEventListener('message', e => {
            if (socket !== this.socket) return;
            if (typeof e.data === 'string') this.onMessage(JSON.parse(e.data)); else this.draw(new Uint8Array(e.data));
        });
        socket.addEventListener('close', e => { if (socket === this.socket) this.onClose(e.code); });
    }

    send(message) {
        if (this.socket && this.socket.readyState === WebSocket.OPEN) this.socket.send(JSON.stringify(message));
    }

    type(bytes) {
        // The terminal answers some questions in the output by itself. In old
        // output they were answered before.
        if (this.muted || this.socket.readyState !== WebSocket.OPEN) return;
        for (let at = 0; at < bytes.length; at += PASTE_CHUNK) this.socket.send(bytes.subarray(at, at + PASTE_CHUNK));
    }

    draw(bytes) {
        const old = this.old > 0;
        if (old) { this.old -= bytes.length; this.muted++; }
        this.term.write(bytes, () => {
            if (old) this.muted--;
            this.send({ type: 'drawn', bytes: bytes.length });
        });
    }

    onMessage(m) {
        switch (m.type) {
        case 'open':
            this.session = m.session;
            this.lostAt = 0;
            this.old = m.bytes || 0;
            this.term.reset();
            if (!this.opened && m.cols) this.term.resize(m.cols, m.rows);
            this.setState('starting');
            this.hideNote();
            break;
        case 'hostkey': this.askAboutServer(m); break;
        case 'ready': this.setState('ready'); break;
        case 'exit':
            this.end(m.code === undefined ? 'The connection has ended.' : 'The session has ended' + (m.code ? ' with exit code ' + m.code : '') + '.', { below: true });
            break;
        case 'error':
            if (m.reason === 'gone' && this.to.session && this.state === 'starting') this.close();
            else this.end(m.error, { ...m, below: m.reason === 'gone' });
            break;
        }
    }

    onClose(code) {
        if (this.state === 'ended' || this.closed) return;
        if (code === CLOSE_TAKEN) { this.end('This terminal is shown by another page now.', { below: true }); return; }
        if (!this.session) { this.end('The host cannot be reached.'); return; }
        this.lostAt = this.lostAt || Date.now();
        if (Date.now() - this.lostAt > GIVE_UP_MS) { this.end('The connection to the host was lost.', { below: true }); return; }
        this.setState('lost');
        this.showNote({ below: true }, h('span', null, 'The connection to the host was lost. Trying again…'));
        setTimeout(() => { if (!this.closed && this.state === 'lost') this.connect(); }, RETRY_MS);
    }

    setState(state) {
        this.state = state;
        const [dot, text] = STATES[state];
        this.window.status.replaceChildren(h('span', { class: 'status-dot ' + dot }), text);
        this.window.status.className = 'v-float-status ' + state;
        changed();
    }

    get stateText() { return STATES[this.state][1]; }

    /* ---- messages over the terminal ---- */

    showNote({ below }, ...content) {
        this.note.classList.toggle('below', !!below);
        this.note.replaceChildren(...content);
        show(this.note, true);
        this.fitIn();
        const first = this.note.querySelector('button.primary') || this.note.querySelector('button');
        if (first && this.active) first.focus(); // not away from another window
    }

    hideNote() {
        show(this.note, false);
        this.fitIn();
    }

    askAboutServer({ key_type, fingerprint }) {
        const answer = accept => { this.hideNote(); this.send({ type: 'hostkey', accept }); this.focus(); };
        const file = (key_type.match(/rsa|ecdsa|ed25519/) || ['ed25519'])[0];
        this.showNote({},
            h('h3', null, 'Is this the right computer?'),
            h('p', null, 'This is the first connection to ' + this.to.host + '. Its key has the fingerprint'),
            h('code', null, fingerprint),
            h('p', null, 'To be sure, run this on that computer. It has to show the same.'),
            h('code', null, 'ssh-keygen -lf /etc/ssh/ssh_host_' + file + '_key.pub'),
            h('div', { class: 'v-row-end' },
                h('button', { class: 'v-btn', onclick: () => answer(false) }, 'Cancel'),
                h('button', { class: 'v-btn primary', onclick: () => answer(true) }, 'Connect')));
    }

    end(text, { below, reason, fingerprint, known_fingerprint } = {}) {
        this.session = '';
        this.setState('ended');
        const again = (label, change) => h('button', { class: 'v-btn', onclick: () => this.again(change) }, label);
        const actions = h('div', { class: 'v-row-end' });
        if (reason === 'old_algorithms') actions.append(again('Connect anyway', { old_algorithms: true }));
        else if (reason === 'key_changed') {
            if (account.administration) actions.append(h('button', { class: 'v-btn', onclick: () => { location.hash = '#/settings/security'; } }, 'Known servers'));
            actions.append(again('Connect again'));
        } else actions.append(again('Connect again'));
        actions.append(h('button', { class: 'v-btn primary', onclick: () => this.close() }, 'Close'));
        this.showNote({ below },
            h('span', null, text),
            reason === 'key_changed' ? h('p', null, 'Known: ', h('code', null, known_fingerprint), h('br'), 'Now: ', h('code', null, fingerprint)) : '',
            actions);
    }

    again(change) {
        Object.assign(this.to, change);
        delete this.to.session;
        this.hideNote();
        this.lostAt = 0;
        this.setState('starting');
        if (!this.term) { this.start(true); return; }
        this.term.reset();
        this.connect();
        this.focus();
    }

    /* ---- keys and place ---- */

    // Ctrl+C copies if text is marked, Ctrl+V pastes. Both work with Shift too.
    onKey(e) {
        if (!e.ctrlKey || e.altKey || e.metaKey) return true;
        const key = e.key.toLowerCase();
        if (key === 'v') return false; // the browser pastes
        if (key === 'c' && (e.shiftKey || this.term.hasSelection())) {
            e.preventDefault();
            if (e.type === 'keydown' && this.term.hasSelection()) {
                copyText(this.term.getSelection()).catch(toastError).finally(() => this.term.focus());
                this.term.clearSelection();
            }
            return false;
        }
        return true;
    }

    // Fits the terminal into the window, once it is visible
    fitIn() {
        if (!this.term || !this.screen.offsetWidth) return;
        if (!this.opened) {
            this.opened = true;
            this.term.open(this.screen);
        }
        // A message below the terminal must not hide its last lines
        this.screen.style.bottom = !this.note.hidden && this.note.classList.contains('below') ? this.note.offsetHeight + 'px' : '';
        this.fit.fit();
        this.drawSize();
    }

    get active() { return this.window.el.contains(document.activeElement); }

    drawSize() { setText(this.size, this.term.cols + ' × ' + this.term.rows); }

    copyAll() {
        if (!this.term) return;
        const buffer = this.term.buffer.active, lines = [];
        for (let i = 0; i < buffer.length; i++) {
            const line = buffer.getLine(i);
            if (line.isWrapped && lines.length) lines[lines.length - 1] += line.translateToString(true);
            else lines.push(line.translateToString(true));
        }
        copyText(lines.join('\n').trimEnd() + '\n').then(() => toast('Copied'), toastError).finally(() => this.focus());
    }

    show() {
        this.window.show();
        this.fitIn();
        this.focus();
    }

    focus() {
        if (this.window.hidden) return;
        const button = !this.note.hidden && this.note.querySelector('button.primary');
        if (button) button.focus(); else if (this.opened) this.term.focus();
    }

    async askToClose() {
        if (this.state === 'ready' && !await confirmBox({ title: 'Close this terminal?', text: 'Programs running in ' + this.title + ' end.', action: 'Close', danger: true })) return;
        this.close();
    }

    close() {
        this.closed = true;
        this.send({ type: 'close' });
        if (this.socket) this.socket.close();
        if (this.term) this.term.dispose();
        this.window.remove();
        terminals.all.splice(terminals.all.indexOf(this), 1);
        changed();
        terminals.onLeave();
    }
}

/* ------------------------------------------------------ all terminals */

const listeners = [];

export const terminals = {
    all: [],
    onLeave: () => {}, // a window was hidden or closed, set by the viewer

    onChange(fn) { listeners.push(fn); },

    open(to, place, focus = true) {
        const terminal = new Terminal(to, place);
        terminals.all.push(terminal);
        changed();
        terminal.start(focus);
    },

    // Goes on with the terminals that were open before a reload
    restore() {
        let list = [];
        try { list = JSON.parse(sessionStorage.getItem(OPEN_WINDOWS)) || []; } catch { /* nothing usable */ }
        for (const { place, active, ...to } of list) terminals.open(to, place, !!active);
    }
};

function remember() {
    const list = terminals.all.filter(t => t.session).sort((a, b) => a.window.level - b.window.level)
        .map(t => ({ ...t.to, session: t.session, place: t.window.place, active: t.active }));
    try { sessionStorage.setItem(OPEN_WINDOWS, JSON.stringify(list)); } catch { /* not allowed here */ }
}
window.addEventListener('pagehide', remember); // with the window that has the keys

function changed() {
    remember();
    for (const fn of listeners) fn();
}

// The number of open terminals, for a button that opens the box below
export function newTerminalCount() {
    const el = h('span', { class: 'v-badge', hidden: true });
    terminals.onChange(() => { setText(el, String(terminals.all.length)); show(el, terminals.all.length > 0); });
    return el;
}

// The content of the "Terminal" box in the toolbar: the open terminals and
// the ways to a new one. done() closes the box.
export function newTerminalBox(done) {
    const connect = to => { done(); terminals.open(to); };
    const text = props => h('input', { type: 'text', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', required: true, ...props });
    const section = (title, ...content) => h('section', null, h('h3', null, title), ...content);

    const openList = h('div', { class: 'v-menu' });
    const opened = section('Open', openList);
    const drawOpen = () => {
        show(opened, terminals.all.length > 0);
        openList.replaceChildren(...terminals.all.map(t => h('button', { class: 'v-menu-item', onclick: () => { done(); t.show(); } },
            h('span', { class: 'status-dot ' + STATES[t.state][0] }), h('span', null, t.title),
            h('small', null, t.window.hidden ? 'hidden' : t.state === 'ready' ? '' : STATES[t.state][1]))));
    };
    terminals.onChange(drawOpen);

    const user = h('select', { 'aria-label': 'User' });
    const server = text({ placeholder: '192.168.1.10 or name.local' });
    const port = h('input', { type: 'number', min: 1, max: 65535, value: '22', required: true });
    const name = text({ placeholder: 'root' });
    const knownList = h('div', { class: 'v-menu' });
    const known = section('Known servers', knownList);
    known.hidden = true;
    const el = h('div', { class: 'v-term-box' }, opened,
        section('This host', h('form', { class: 'v-row', onsubmit: e => {
            e.preventDefault();
            connect({ host: '127.0.0.1', port: 22, user: user.value || 'root' });
        } }, user, h('button', { class: 'v-btn primary', type: 'submit' }, 'Connect'))),
        section('Another computer over SSH', h('form', { class: 'v-stack', onsubmit: e => {
            e.preventDefault();
            connect({ host: server.value.trim(), port: Number(port.value), user: name.value.trim() });
        } },
        h('div', { class: 'v-term-fields' },
            h('label', { class: 'v-field' }, 'Name or address', server),
            h('label', { class: 'v-field' }, 'Port', port)),
        h('div', { class: 'v-term-fields' },
            h('label', { class: 'v-field' }, 'User', name),
            h('button', { class: 'v-btn primary', type: 'submit' }, 'Connect')))),
        known);

    let users = null;
    return {
        el,
        opened() {
            drawOpen();
            server.focus();
            api('GET', '/api/v1/terminal/servers').then(list => {
                knownList.replaceChildren(...list.map(s => h('button', { class: 'v-menu-item', onclick: () => connect({ host: s.host, port: s.port, user: s.user }) }, target(s))));
                show(known, list.length > 0);
            }).catch(toastError);
            users = users || api('GET', '/api/v1/terminal/users').then(who => {
                const names = who.users.length ? who.users : [who.current];
                user.replaceChildren(...names.map(n => h('option', { value: n }, n)));
                user.value = names.includes(who.current) ? who.current : names[0];
            }).catch(() => { users = null; });
        }
    };
}
