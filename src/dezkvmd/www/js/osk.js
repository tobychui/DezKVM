/*
    osk.js — the on-screen keyboard

    A key is pressed as long as it is held. With "Hold keys" on, and always
    for Ctrl, Shift, Alt and Win, a click holds the key until the next one.
*/
import { h, show } from './util.js';
import { icon } from './icons.js';
import { keyName, isModifier, shortcutName, MAX_KEYS } from './input.js';
import { layout, onKey } from './layouts.js';
import { modifierName } from './machines.js';

const US_ROWS = [
    'Escape F1 F2 F3 F4 F5 F6 F7 F8 F9 F10 F11 F12 PrintScreen ScrollLock Pause',
    'Backquote Digit1 Digit2 Digit3 Digit4 Digit5 Digit6 Digit7 Digit8 Digit9 Digit0 Minus Equal Backspace:2 Insert Home PageUp',
    'Tab:1.5 KeyQ KeyW KeyE KeyR KeyT KeyY KeyU KeyI KeyO KeyP BracketLeft BracketRight Backslash:1.5 Delete End PageDown',
    'CapsLock:1.8 KeyA KeyS KeyD KeyF KeyG KeyH KeyJ KeyK KeyL Semicolon Quote Enter:2.2 -:3',
    'ShiftLeft:2.3 KeyZ KeyX KeyC KeyV KeyB KeyN KeyM Comma Period Slash ShiftRight:2.7 -:1 ArrowUp -:1',
    'ControlLeft:1.4 MetaLeft:1.2 AltLeft:1.2 Space:6.2 AltRight:1.2 MetaRight:1.2 ContextMenu:1.2 ControlRight:1.4 ArrowLeft ArrowDown ArrowRight'
];
const NUMPAD = [
    'NumLock NumpadDivide NumpadMultiply NumpadSubtract',
    'Numpad7 Numpad8 Numpad9 NumpadAdd',
    'Numpad4 Numpad5 Numpad6 NumpadDecimal',
    'Numpad1 Numpad2 Numpad3 NumpadEnter',
    'Numpad0:4'
];

// The rows of the current layout. Outside of the US one key more is next to the
// left Shift, and Enter covers two rows.
function rows() {
    const { id, keys } = layout();
    if (!keys.IntlBackslash && !keys.IntlRo) return US_ROWS;
    const own = [...US_ROWS];
    own[2] = own[2].replace('Backslash:1.5', 'Enter:1.5');
    own[3] = own[3].replace('Enter:2.2', 'Backslash Enter:1.2');
    if (keys.IntlBackslash) own[4] = own[4].replace('ShiftLeft:2.3', 'ShiftLeft:1.3 IntlBackslash');
    if (keys.IntlRo) own[4] = own[4].replace('ShiftRight:2.7', 'IntlRo ShiftRight:1.7');
    if (keys.IntlYen) own[1] = own[1].replace('Backspace:2', 'IntlYen Backspace:1:Back');
    if (id === 'jp') own[5] = own[5].replace('Space:6.2', 'NonConvert Space:3.2 Convert KanaMode');
    return own;
}

const SHORT = {
    NumpadDivide: '/', NumpadMultiply: '*', NumpadSubtract: '-', NumpadAdd: '+', NumpadDecimal: '.', NumpadEnter: 'Enter', NumLock: 'Num',
    CapsLock: 'Caps', ScrollLock: 'ScrLk', ControlRight: 'Ctrl', ShiftRight: 'Shift', Space: ''
};
const label = code => {
    if (code === 'AltRight' && Object.values(layout().keys).some(key => key[2])) return 'AltGr';
    if (/^(Alt|Meta)Right$/.test(code)) return modifierName(code.replace('Right', 'Left'));
    return code in SHORT ? SHORT[code] : keyName(code).replace(/^Num /, '');
};

export function newOnScreenKeyboard(viewer) {
    const held = new Map(); // code -> button
    let holdAll = false;

    const input = () => viewer.session && viewer.session.input;
    const send = (down, code) => { if (input()) input().press(down, code); };
    function release(code) {
        const button = held.get(code);
        if (!button) return;
        held.delete(code);
        button.classList.remove('held');
        send(false, code);
    }
    const releaseAll = () => [...held.keys()].forEach(release);

    function keyButton(spec) {
        const [code, width, text] = spec.split(':');
        const style = 'flex-grow:' + (width || 1);
        if (code === '-') return h('span', { class: 'v-osk-gap', style });
        const [plain, shift, altGr] = onKey(code);
        const button = h('button', { class: 'v-key', style, tabindex: '-1', title: keyName(code) },
            shift && shift !== plain.toUpperCase() && h('small', null, shift), altGr && h('small', { class: 'altgr' }, altGr), text || label(code));
        button.addEventListener('pointerdown', e => {
            e.preventDefault();
            if (isModifier(code) || holdAll) {
                if (held.has(code)) { release(code); return; }
                if (held.size >= MAX_KEYS) return;
                held.set(code, button);
                button.classList.add('held');
                send(true, code);
                return;
            }
            button.setPointerCapture(e.pointerId);
            send(true, code);
            const up = () => {
                button.removeEventListener('pointerup', up);
                button.removeEventListener('pointercancel', up);
                send(false, code);
                if (!holdAll) releaseAll(); // modifiers count for one key
            };
            button.addEventListener('pointerup', up);
            button.addEventListener('pointercancel', up);
        });
        return button;
    }
    const block = (rows, name) => h('div', { class: name }, rows.map(row =>
        h('div', { class: 'v-osk-row' }, row.split(' ').map(keyButton))));

    const main = h('div', { class: 'v-osk-main' });
    let shown = '';

    const chips = h('div', { class: 'v-chips' });
    const hold = h('button', { class: 'v-btn small', 'aria-pressed': 'false', title: 'Keys stay down until they are clicked again', onclick: () => {
        holdAll = !holdAll;
        hold.setAttribute('aria-pressed', String(holdAll));
        if (!holdAll) releaseAll();
    } }, 'Hold keys');
    const head = h('div', { class: 'v-osk-head' }, chips, hold,
        h('button', { class: 'v-icon-btn', title: 'Close', 'aria-label': 'Close', onclick: () => keyboard.toggle(false) }, icon('close')));
    const el = h('div', { class: 'v-osk', role: 'group', 'aria-label': 'On-screen keyboard', hidden: true }, head,
        h('div', { class: 'v-osk-keys' }, main, block(NUMPAD, 'v-osk-pad')));

    // Clicks must not take the focus away from the remote screen
    el.addEventListener('mousedown', e => e.preventDefault());

    // It can be moved by its head
    head.addEventListener('pointerdown', e => {
        if (e.target.closest('button')) return;
        const box = el.getBoundingClientRect(), dx = e.clientX - box.left, dy = e.clientY - box.top;
        head.setPointerCapture(e.pointerId);
        const move = m => {
            el.style.left = Math.max(0, Math.min(window.innerWidth - box.width, m.clientX - dx)) + 'px';
            el.style.top = Math.max(0, Math.min(window.innerHeight - box.height, m.clientY - dy)) + 'px';
            el.style.bottom = 'auto';
            el.style.transform = 'none';
        };
        head.addEventListener('pointermove', move);
        head.addEventListener('lostpointercapture', () => head.removeEventListener('pointermove', move), { once: true });
    });

    const keyboard = {
        el,
        get visible() { return !el.hidden; },
        toggle(on = el.hidden) {
            if (on) { el.style.cssText = ''; keyboard.update(); } else releaseAll();
            show(el, on);
            viewer.update();
        },
        // Shows the keys of another layout
        relabel() {
            if (shown === layout().id) return;
            releaseAll();
            shown = layout().id;
            main.replaceChildren(...block(rows(), '').childNodes);
        },
        update() {
            keyboard.relabel();
            chips.replaceChildren(...viewer.session.shortcuts.map(s => h('button', {
                class: 'v-chip', tabindex: '-1', onclick: () => input() && input().combination(s.split('+'))
            }, shortcutName(s))));
        }
    };
    return keyboard;
}
