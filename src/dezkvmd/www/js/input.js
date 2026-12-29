/*
    input.js — keyboard and mouse of the remote computer

    Commands go over a websocket to the keyboard chip (mod/kvmhid/handler.go).
    Every command carries an id and is answered once the chip has it, so
    none is dropped on the way. The host also says whether this page has
    keyboard and mouse at all (see session.js), or somebody else does. Mouse moves are merged while two of them are
    on the way, which keeps the pointer close to the hand on a slow link.

    Keys only count while the screen has the focus. When it loses the focus,
    everything that is still held down is released.
*/
import { clamp } from './util.js';
import { layout, onKey } from './layouts.js';
import { modifierName, swapsKeys } from './machines.js';
import { MagicKey } from './magic-key.js';

const KEY_DOWN = 0, KEY_UP = 1, MOUSE_MOVE = 2, BUTTON_DOWN = 3, BUTTON_UP = 4, SCROLL = 5,
    TEXT = 7, TEXT_STOP = 8, TAKE = 9, AWAY = 10, BACK = 11, RESET = 0xFF; // as in mod/kvmhid/typedef.go
const CLOSE_AWAY = 4004;

const RETRY_MS = 2000;
const ANSWER_MS = 500;
const MOVES_ON_THE_WAY = 2;
const SCROLL_GAP_MS = 30;       // the host ignores scrolling closer to the last move
const SCROLL_STEP = 40;         // pixels per step, touchpads send many small ones
const PASTE_WAIT_MS = 200;
const ALTGR_MS = 30;
export const MAX_KEYS = 6;

const CTRL = 17, SHIFT = 16, ALT = 18, META = 91, ENTER = 13;

/* Keys by their event.code name -> key code that the host understands.
   Used for shortcuts, and where the browser gives no key code. */
const CODES = {
    Escape: 27, Tab: 9, CapsLock: 20, Space: 32, Enter: ENTER, Backspace: 8, Insert: 45, Delete: 46,
    Home: 36, End: 35, PageUp: 33, PageDown: 34, ArrowLeft: 37, ArrowUp: 38, ArrowRight: 39, ArrowDown: 40,
    PrintScreen: 44, ScrollLock: 145, Pause: 19, NumLock: 144, ContextMenu: 93,
    Backquote: 192, Minus: 189, Equal: 187, BracketLeft: 219, BracketRight: 221, Backslash: 220,
    Semicolon: 186, Quote: 222, Comma: 188, Period: 190, Slash: 191,
    NumpadDivide: 111, NumpadMultiply: 106, NumpadSubtract: 109, NumpadAdd: 107, NumpadDecimal: 110, NumpadEnter: ENTER,
    ControlLeft: CTRL, ControlRight: CTRL, ShiftLeft: SHIFT, ShiftRight: SHIFT,
    AltLeft: ALT, AltRight: ALT, MetaLeft: META, MetaRight: META,
    // Only on some keyboards: in Europe, Brazil and Japan
    IntlBackslash: 226, IntlRo: 193, IntlYen: 255, Convert: 28, NonConvert: 29, KanaMode: 21
};
for (let i = 0; i < 26; i++) CODES['Key' + String.fromCharCode(65 + i)] = 65 + i;
for (let i = 0; i < 10; i++) { CODES['Digit' + i] = 48 + i; CODES['Numpad' + i] = 96 + i; }
for (let i = 1; i <= 12; i++) CODES['F' + i] = 111 + i;

const NAMES = {
    ControlLeft: 'Ctrl', ControlRight: 'Right Ctrl', ShiftLeft: 'Shift', ShiftRight: 'Right Shift',
    Escape: 'Esc', Delete: 'Del', Insert: 'Ins', PageUp: 'PgUp', PageDown: 'PgDn', PrintScreen: 'PrtSc',
    ArrowLeft: '←', ArrowUp: '↑', ArrowRight: '→', ArrowDown: '↓', ContextMenu: 'Menu', NumpadEnter: 'Num Enter',
    Backquote: '`', Minus: '-', Equal: '=', BracketLeft: '[', BracketRight: ']', Backslash: '\\',
    Semicolon: ';', Quote: "'", Comma: ',', Period: '.', Slash: '/', IntlBackslash: 'Key next to Shift', IntlRo: 'Ro', IntlYen: '¥'
};
// Keys whose character depends on the layout
const CHARACTER_KEY = /^(Key.|Digit.|Intl.*|Back(quote|slash)|Bracket.*|Minus|Equal|Semicolon|Quote|Comma|Period|Slash)$/;

export const knownKey = code => code in CODES;
export const isModifier = code => /^(Control|Shift|Alt|Meta)(Left|Right)$/.test(code);
export function keyName(code) {
    const [printed] = onKey(code), capital = printed.toUpperCase();
    if (printed) return capital.length === 1 ? capital : printed;
    return modifierName(code) || NAMES[code] || code.replace(/^(Key|Digit)/, '').replace(/^Numpad/, 'Num ');
}
export const shortcutName = shortcut => shortcut.split('+').map(keyName).join(' + ');

/* A key as the host wants it. The numpad Enter counts as a "right" key. */
function keyOf(code, keyCode) {
    return { keycode: keyCode || CODES[code], right: isModifier(code) && code.endsWith('Right') || code === 'NumpadEnter' };
}

// options: uuid, client, prefs (live object), pictureRect(), onState(open),
// onControl({ main, input, moved, error }), onAway() after the host closed the
// connection because the window was in the background for minutes, busy() while
// it has to stay there, onPlace(whether the host counts these minutes), isOff()
// while the settings switch the keyboard off, onMagic(what the magic key
// collected, or null), onPaste(text, keys)
export class Input {
    constructor(screen, options) {
        Object.assign(this, options);
        this.screen = screen;
        this.open = false;
        this.background = false;    // the host counts the time in the background
        this.staying = false;
        this.active = false;        // keys and mouse of this page count
        this.answers = new Map();   // id -> { resolve, timer }
        this.lastId = 0;
        this.keys = new Map();      // event.code -> key that is held down
        this.buttons = 0;           // like event.buttons
        this.move = null;           // the next mouse move
        this.movesOut = 0;
        this.scrollBy = 0;
        this.lastPointer = 0;
        this.pasteWith = 'ControlLeft';
        this.ctrlAt = 0;            // when the left Ctrl was pressed
        this.ctrlIsNew = false;     // and the magic key did not have it yet
        this.magic = new MagicKey({
            max: MAX_KEYS, sendAll: keys => this.pressAll(keys), onChange: this.onMagic
        });
        this.off = new AbortController();
        this.listen();
        this.connect();
    }

    /* ------------------------------------------------------ websocket */

    connect() {
        if (this.closed) return;
        if (this.isOff()) { // by the settings, which can change
            queueMicrotask(() => { if (!this.closed) this.onState(false); });
            this.retry = setTimeout(() => this.connect(), RETRY_MS);
            return;
        }
        const scheme = window.location.protocol === 'https:' ? 'wss://' : 'ws://';
        const socket = new WebSocket(scheme + window.location.host + '/api/v1/hid/' + this.uuid + '/events?client=' + this.client);
        this.socket = socket;
        socket.addEventListener('open', () => {
            this.open = this.fresh = true;
            this.tellPlace();
            this.onState(true);
        });
        socket.addEventListener('message', event => {
            let message;
            try { message = JSON.parse(event.data); } catch { return; }
            if (message.type === 'control') this.setControl(message);
            else if (message.type === 'typing') { if (this.progress) this.progress(message.done, message.all); }
            else this.answered(message.rid, message);
        });
        socket.addEventListener('close', event => {
            if (this.socket !== socket) return;
            this.open = false;
            this.setBackground(false);
            this.deactivate();
            for (const id of [...this.answers.keys()]) this.answered(id, { status: 'error' });
            if (this.closed) return;
            if (event.code === CLOSE_AWAY) { this.onAway(); return; }
            this.onState(false);
            this.retry = setTimeout(() => this.connect(), RETRY_MS);
        });
    }

    // The host makes room for others when a window is in the background for long
    tellPlace() {
        if (!document.hidden) this.staying = false;
        const background = document.hidden && !this.staying && !this.busy();
        if (!this.open || background === this.background) return;
        this.socket.send(JSON.stringify({ event: background ? AWAY : BACK }));
        this.setBackground(background);
    }

    setBackground(on) {
        if (this.background === on) return;
        this.background = on;
        this.onPlace(on);
    }

    // Goes on in the background, until the user has looked at the window again
    stay() {
        this.staying = true;
        this.tellPlace();
    }

    close() {
        this.releaseAll();
        this.magic.end();
        this.closed = true;
        this.setBackground(false);
        clearTimeout(this.retry);
        clearTimeout(this.scrollTimer);
        clearTimeout(this.pasteTimer);
        this.off.abort();
        if (this.locked) document.exitPointerLock();
        if (this.socket) this.socket.close();
    }

    setControl(control) {
        const { input } = control;
        if (!input) this.deactivate(); else this.active = true;
        // The chip may still hold keys from before the host was started
        if (input && this.fresh) this.command({ event: RESET }, 3000);
        this.fresh = false;
        this.onControl(control);
    }

    // Somebody else has the keyboard, or nobody. The host releases the keys.
    deactivate() {
        this.active = false;
        this.keys.clear();
        this.buttons = 0;
        this.move = null;
        this.magic.end();
        if (this.locked) document.exitPointerLock();
    }

    // Asks for keyboard and mouse, the answer comes to onControl
    take() { return this.send({ event: TAKE }); }

    answered(id, answer) {
        const waiting = this.answers.get(id);
        if (!waiting) return;
        this.answers.delete(id);
        clearTimeout(waiting.timer);
        waiting.resolve(answer);
    }

    // Resolves to the answer of the host. Its status is 'ok', 'error',
    // 'watching' or 'typing', or 'timeout' after wait ms (0 waits forever).
    send(cmd, wait = ANSWER_MS) {
        if (!this.open || this.socket.readyState !== WebSocket.OPEN) return Promise.resolve({ status: 'error' });
        return new Promise(resolve => {
            const id = 'r' + (++this.lastId);
            this.answers.set(id, { resolve, timer: wait && setTimeout(() => this.answered(id, { status: 'timeout' }), wait) });
            this.socket.send(JSON.stringify({ ...cmd, rid: id }));
        });
    }

    // A key or something of the mouse. Resolves to the status.
    async command(cmd, wait) {
        return this.active ? (await this.send(cmd, wait)).status : 'watching';
    }

    /* -------------------------------------------------- sending keys */

    key(down, key) {
        return this.command({ event: down ? KEY_DOWN : KEY_UP, keycode: key.keycode, is_right_modifier_key: key.right });
    }

    // A key of the on-screen keyboard
    press(down, code, id = code) {
        if (down) this.keys.set(id, keyOf(code)); else this.keys.delete(id);
        this.key(down, keyOf(code));
    }

    // Presses all keys in order, then releases them. Codes are event.code names.
    combination(codes) { return this.pressAll(codes.map(code => keyOf(code))); }

    async pressAll(keys) {
        for (const key of keys) await this.key(true, key);
        for (const key of keys.reverse()) await this.key(false, key);
    }

    async reset() {
        this.keys.clear();
        this.buttons = 0;
        return this.command({ event: RESET }, 3000);
    }

    releaseAll() {
        for (const key of this.keys.values()) this.key(false, key);
        this.keys.clear();
        for (const [bit, button] of [[1, 1], [2, 2], [4, 3]]) {
            if (this.buttons & bit) this.command({ event: BUTTON_UP, mouse_button: button });
        }
        this.buttons = 0;
    }

    /* ------------------------------------------------------ listeners */

    listen() {
        const on = (target, type, fn, options) =>
            target.addEventListener(type, fn, { signal: this.off.signal, ...options });
        on(this.screen, 'keydown', e => this.keyDown(e));
        on(this.screen, 'keyup', e => this.keyUp(e));
        // The screen is no text field, so the browser sends the paste to the
        // page and not to the element with the focus
        on(document, 'paste', e => { if (this.active && document.activeElement === this.screen) this.paste(e); });
        on(this.screen, 'blur', () => {
            this.releaseAll();
            // The Win key opens a menu here, but the combination goes on after
            // that. Only another field of the page ends it.
            setTimeout(() => { if (document.activeElement !== this.screen) this.magic.end(); });
        });
        on(window, 'blur', () => this.releaseAll());
        on(document, 'visibilitychange', () => this.tellPlace());
        on(this.screen, 'mousemove', e => { if (!this.buttons) this.mouseMove(e); });
        on(this.screen, 'mousedown', e => this.mouseDown(e));
        // The buttons may be released outside of the screen
        on(window, 'mousemove', e => { if (this.buttons) this.mouseMove(e); });
        on(window, 'mouseup', e => this.mouseUp(e));
        on(this.screen, 'wheel', e => this.wheel(e), { passive: false });
        on(this.screen, 'contextmenu', e => e.preventDefault());
        on(this.screen, 'dragstart', e => e.preventDefault());
    }

    /* ------------------------------------------------------- keyboard */

    // Ctrl and the Windows / Command key can change places
    swap(code) {
        if (!swapsKeys(this.prefs)) return code;
        if (/^Control/.test(code)) return code.replace('Control', 'Meta');
        if (/^Meta/.test(code)) return code.replace('Meta', 'Control');
        return code;
    }

    // The key code goes by the character that this computer has on the key.
    // That fits a remote computer with the US layout. With another layout the
    // place of the key counts, as on a keyboard that is plugged in there.
    // 229 comes from input methods, the real key is in the code then.
    keyFor(e, code) {
        const byPlace = isModifier(code) || layout().id !== 'us' && CHARACTER_KEY.test(code);
        const usable = e.keyCode && e.keyCode !== 229 && !byPlace;
        const key = keyOf(code, usable ? e.keyCode : undefined);
        if (!key.keycode) key.keycode = e.keyCode; // no code: a virtual keyboard
        return key;
    }

    keyDown(e) {
        if (!this.active) return; // the keys stay with the browser
        // With this setting the browser delivers the text of Ctrl+V first
        if (this.prefs.ask_on_paste && !this.magic.on && e.code === 'KeyV' && (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey) {
            if (e.repeat) return;
            this.pasteWith = this.swap(e.metaKey ? 'MetaLeft' : 'ControlLeft');
            this.pasteTimer = setTimeout(() => this.sendPasteKeys(), PASTE_WAIT_MS);
            return;
        }
        e.preventDefault();
        e.stopPropagation();
        if (e.repeat) return; // the remote computer repeats held keys by itself
        const id = e.code || 'k' + e.keyCode;

        // Windows reports AltGr as Ctrl and Alt. The remote computer makes that
        // itself if it needs it.
        if (e.code === 'ControlLeft') this.ctrlAt = e.timeStamp;
        if (e.code === 'AltRight' && e.key === 'AltGraph' && e.timeStamp - this.ctrlAt < ALTGR_MS) this.forgetCtrl();

        const code = this.swap(e.code);
        if (e.code && e.code === this.prefs.magic_key) {
            if (!this.magic.on) this.releaseAll();
            this.magic.press(e.code);
            return;
        }
        if (this.magic.on) { this.collect(e); return; }
        const key = this.keyFor(e, code);
        if (!key.keycode) return;
        this.keys.set(id, key);
        this.key(true, key);
    }

    // A key for the magic key
    collect(e) {
        if (e.code === 'Backspace') { this.magic.remove(); return; }
        if (e.code && !knownKey(e.code)) return;
        const id = e.code || 'k' + e.keyCode, code = this.swap(e.code), key = this.keyFor(e, code);
        if (!key.keycode) return;
        const isNew = this.magic.add({ ...key, id, name: code ? keyName(code) : e.key, first: isModifier(code) });
        if (id === 'ControlLeft') this.ctrlIsNew = isNew;
    }

    // The left Ctrl was no key of its own
    forgetCtrl() {
        const ctrl = this.keys.get('ControlLeft');
        if (ctrl) {
            this.key(false, ctrl);
            this.keys.delete('ControlLeft');
        } else if (this.magic.on && this.ctrlIsNew) {
            this.magic.remove('ControlLeft');
        }
    }

    keyUp(e) {
        if (!this.active) return;
        e.preventDefault();
        e.stopPropagation();
        const id = e.code || 'k' + e.keyCode;
        const key = this.keys.get(id);
        if (this.magic.on && e.code === 'PrintScreen') this.collect(e); // Windows only reports its release
        if (key) {
            this.keys.delete(id);
            this.key(false, key);
        }
        // macOS does not report other keys that are released while Command is held
        if (e.key === 'Meta') {
            for (const [other, held] of [...this.keys]) {
                if (isModifier(other)) continue;
                this.keys.delete(other);
                this.key(false, held);
            }
        }
    }

    /* ---- pasting ---- */

    paste(e) {
        e.preventDefault();
        clearTimeout(this.pasteTimer);
        const text = e.clipboardData ? e.clipboardData.getData('text') : '';
        if (!text) { this.sendPasteKeys(); return; }
        this.releaseAll(); // Ctrl is still held down
        this.onPaste(text, shortcutName(this.pasteWith + '+KeyV'));
    }

    // Ctrl+V as keys, also when Ctrl was released for the question
    sendPasteKeys() {
        const held = [...this.keys.values()].some(k => k.keycode === CODES[this.pasteWith]);
        return this.combination(held ? ['KeyV'] : [this.pasteWith, 'KeyV']);
    }

    /* ---------------------------------------------------------- mouse */

    get relative() { return !!this.prefs.enable_relative_mouse_mode; }
    get locked() { return document.pointerLockElement === this.screen; }

    // Where the pointer is on the remote screen, 0 to 4095
    position(e) {
        const r = this.pictureRect();
        if (!r) return null;
        const x = (e.clientX - r.left) / r.width, y = (e.clientY - r.top) / r.height;
        return {
            x: clamp(Math.round(x * 4096), 0, 4095), y: clamp(Math.round(y * 4096), 0, 4095),
            inside: x >= 0 && x <= 1 && y >= 0 && y <= 1
        };
    }

    mouseMove(e) {
        if (!this.active) return;
        if (this.relative) {
            if (!this.locked) return;
            const speed = (this.prefs.relative_mouse_sensitivity || 5) / 5;
            this.move = this.move || { dx: 0, dy: 0 };
            this.move.dx += e.movementX * speed;
            this.move.dy += e.movementY * speed;
        } else {
            const at = this.position(e);
            if (!at) return;
            this.move = { x: at.x, y: at.y };
        }
        if (!this.frame) this.frame = requestAnimationFrame(() => { this.frame = 0; this.sendMove(); });
    }

    sendMove(now) {
        if (!this.move || (!now && (this.scrollTimer || this.movesOut >= MOVES_ON_THE_WAY))) return;
        const cmd = {
            event: MOUSE_MOVE,
            // left 1, middle 2, right 4
            mouse_move_button_state: (this.buttons & 1) | (this.buttons & 4 ? 2 : 0) | (this.buttons & 2 ? 4 : 0)
        };
        if ('x' in this.move) {
            cmd.mouse_x = this.move.x;
            cmd.mouse_y = this.move.y;
            if (!cmd.mouse_x && !cmd.mouse_y) cmd.mouse_x = 1; // 0, 0 means no position
            this.move = null;
        } else {
            cmd.mouse_rel_x = clamp(Math.trunc(this.move.dx), -127, 127);
            cmd.mouse_rel_y = clamp(Math.trunc(this.move.dy), -127, 127);
            this.move.dx -= cmd.mouse_rel_x;
            this.move.dy -= cmd.mouse_rel_y;
            if (!cmd.mouse_rel_x && !cmd.mouse_rel_y) return; // less than a step, kept for later
        }
        this.lastPointer = performance.now();
        this.movesOut++;
        this.command(cmd).then(() => { this.movesOut--; this.sendMove(); });
    }

    mouseDown(e) {
        // The browser gives the focus by itself, unless the page prevents it
        e.preventDefault();
        this.screen.focus({ preventScroll: true });
        if (!this.active) return;
        if (this.relative && !this.locked) {
            this.lock();
            return;
        }
        if (!this.relative) {
            const at = this.position(e);
            if (!at || !at.inside) return;
            this.move = { x: at.x, y: at.y };
        }
        this.sendMove(true);
        this.buttons |= [1, 4, 2][e.button] || 0;
        this.sendButton(BUTTON_DOWN, e.button);
    }

    mouseUp(e) {
        const bit = [1, 4, 2][e.button] || 0;
        if (!(this.buttons & bit)) return; // was not pressed on the remote screen
        e.preventDefault();
        this.sendMove(true);
        this.buttons &= ~bit;
        this.sendButton(BUTTON_UP, e.button);
    }

    sendButton(event, button) {
        const number = [1, 3, 2][button]; // left 1, right 2, middle 3
        if (!number) return;
        this.lastPointer = performance.now();
        this.command({ event, mouse_button: number });
    }

    wheel(e) {
        e.preventDefault();
        if (!this.active || (this.relative && !this.locked)) return;
        this.scrollBy += e.deltaY * (e.deltaMode === 1 ? 33 : e.deltaMode === 2 ? 400 : 1);
        this.scroll();
    }

    scroll() {
        if (this.scrollTimer || Math.abs(this.scrollBy) < SCROLL_STEP) return;
        const wait = this.lastPointer + SCROLL_GAP_MS - performance.now();
        this.scrollTimer = setTimeout(() => {
            this.scrollTimer = 0;
            const by = Math.round(this.scrollBy);
            this.scrollBy = 0;
            this.lastPointer = performance.now();
            this.command({ event: SCROLL, mouse_scroll: by });
            this.sendMove();
        }, Math.max(0, wait));
    }

    async lock() {
        try { await this.screen.requestPointerLock(); } catch { /* the browser wants a pause after Escape */ }
    }

    /* ---------------------------------------------------- typing text */

    // The host types the text. progress(done, all) is called now and then.
    // Resolves to { status, typed, missing }, missing are characters without
    // a key. The status is 'stopped' after stopTyping() and 'watching' when
    // somebody else got the keyboard.
    async type(text, progress) {
        this.progress = progress;
        const answer = await this.send({ event: TEXT, text }, 0);
        this.progress = null;
        return answer;
    }

    stopTyping() {
        if (this.open) this.socket.send(JSON.stringify({ event: TEXT_STOP }));
    }
}
