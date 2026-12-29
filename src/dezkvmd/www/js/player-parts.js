/*
    player-parts.js — what the players of the file viewer have in common:
    buttons, sliders, small menus, and controls that hide themselves
*/
import { h, clamp } from './util.js';
import { icon } from './icons.js';

const IDLE_MS = 2600;

export function timeText(seconds) {
    if (!Number.isFinite(seconds)) return '–:––';
    const s = Math.max(0, Math.floor(seconds)), two = n => String(n).padStart(2, '0');
    return (s >= 3600 ? Math.floor(s / 3600) + ':' + two(Math.floor(s / 60) % 60) : Math.floor(s / 60)) + ':' + two(s % 60);
}

/* ------------------------------------------------------------- buttons */

// After a click with the mouse the focus goes back to the player, or the
// space bar would press the same button again
const giveBack = (el, e) => {
    const stage = el.closest('.mp');
    if (e.detail && stage && stage.contains(document.activeElement)) stage.focus({ preventScroll: true });
};

// The key is only shown in the title
export function control(name, title, key, onclick, kind = '') {
    const el = h('button', { class: 'mp-btn ' + kind, type: 'button', 'data-key': key }, icon(name, 18));
    el.dataset.icon = name;
    label(el, title);
    el.addEventListener('click', e => { onclick(e); giveBack(el, e); });
    return el;
}

function label(el, title) {
    if (el.getAttribute('aria-label') === title) return;
    el.setAttribute('aria-label', title);
    el.title = title + (el.dataset.key ? ' (' + el.dataset.key + ')' : '');
}

export function change(el, name, title, pressed) {
    if (el.dataset.icon !== name) { el.dataset.icon = name; el.replaceChildren(icon(name, 18)); }
    label(el, title);
    if (pressed !== undefined) el.setAttribute('aria-pressed', String(pressed));
}

export function downloadLink(viewer) {
    const el = h('a', { class: 'mp-btn mp-save', title: 'Download', 'aria-label': 'Download' }, icon('download', 18));
    return { el, set() { el.href = viewer.save.href; el.setAttribute('download', viewer.file.name); } };
}

/* ------------------------------------------------------------- sliders */

// pick(part, done) is told where between 0 and 1 the pointer is, tip(part)
// gives the text for the place that it points at.
export function newSlider(name, { pick, tip }) {
    const bubble = h('span', { class: 'mp-tip', hidden: true });
    const track = h('div', { class: 'mp-track' }, h('i', { class: 'mp-loaded' }), h('i', { class: 'mp-fill' }));
    const el = h('div', { class: 'mp-slider', role: 'slider', tabindex: '0', 'aria-label': name, 'aria-valuemin': '0', 'aria-valuemax': '100' },
        track, h('b'), tip && bubble);
    let held = false, last = 0;
    const partOf = e => { const box = track.getBoundingClientRect(); return clamp((e.clientX - box.left) / (box.width || 1), 0, 1); };
    const point = part => {
        const text = tip && tip(part);
        bubble.hidden = !text;
        if (!text) return;
        bubble.textContent = text;
        // Not beyond the ends
        const width = el.clientWidth, half = bubble.offsetWidth / 2;
        bubble.style.left = clamp(part * width, half, Math.max(half, width - half)) + 'px';
    };
    el.addEventListener('pointerdown', e => {
        if (e.button) return;
        e.preventDefault();
        el.setPointerCapture(e.pointerId);
        held = true;
        el.classList.add('held');
        last = partOf(e);
        point(last);
        pick(last, false);
    });
    el.addEventListener('pointermove', e => {
        const part = partOf(e);
        point(part);
        if (held) pick(last = part, false);
    });
    el.addEventListener('lostpointercapture', () => {
        held = false;
        el.classList.remove('held');
        bubble.hidden = true;
        pick(last, true);
    });
    el.addEventListener('pointerleave', () => { if (!held) bubble.hidden = true; });
    return {
        el,
        get held() { return held; },
        set(part, text, loaded = 0) {
            el.style.setProperty('--at', clamp(part || 0, 0, 1));
            el.style.setProperty('--loaded', clamp(loaded || 0, 0, 1));
            el.setAttribute('aria-valuenow', Math.round((part || 0) * 100));
            el.setAttribute('aria-valuetext', text);
        }
    };
}

/* --------------------------------------------------------------- menus */

// A list above its button. fill() gives the parts of it, see choices().
export class Menu {
    constructor(stage, button, fill) {
        Object.assign(this, { stage, button, fill });
        this.el = h('div', { class: 'mp-menu', role: 'menu', hidden: true });
        stage.append(this.el);
        button.setAttribute('aria-haspopup', 'menu');
        this.outside = e => { if (!this.el.contains(e.target) && !button.contains(e.target)) this.close(); };
    }
    get open() { return !this.el.hidden; }
    toggle() { if (this.open) this.close(); else this.show(); }
    show() {
        this.el.replaceChildren(...this.fill(() => this.close()));
        this.el.hidden = false;
        this.button.setAttribute('aria-expanded', 'true');
        const area = this.stage.getBoundingClientRect(), at = this.button.getBoundingClientRect(), width = this.el.offsetWidth;
        this.el.style.left = clamp(at.left + at.width / 2 - width / 2 - area.left, 8, Math.max(8, area.width - width - 8)) + 'px';
        this.el.style.bottom = area.bottom - at.top + 8 + 'px';
        this.el.style.maxHeight = Math.max(80, at.top - area.top - 16) + 'px';
        document.addEventListener('pointerdown', this.outside, true);
    }
    close() {
        if (!this.open) return;
        this.el.hidden = true;
        this.button.setAttribute('aria-expanded', 'false');
        document.removeEventListener('pointerdown', this.outside, true);
        if (this.stage.contains(document.activeElement) || document.activeElement === document.body) this.stage.focus({ preventScroll: true });
    }
    // The arrow keys go through the list
    move(key) {
        const by = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[key], all = [...this.el.querySelectorAll('button')];
        if (!by) return false;
        const at = all.indexOf(document.activeElement);
        all[at < 0 ? (by > 0 ? 0 : all.length - 1) : (at + by + all.length) % all.length].focus();
        return true;
    }
}

// One of several: [[value, label]]. short puts them side by side.
export function choices(title, list, now, pick, short) {
    return h('div', { class: 'mp-choices' + (short ? ' short' : ''), role: 'group', 'aria-label': title }, h('b', null, title),
        h('div', null, list.map(([value, text]) => h('button', { type: 'button', role: 'menuitemradio', 'aria-checked': String(value === now), onclick: () => pick(value) },
            !short && icon('check', 14), h('span', null, text)))));
}

/* ---------------------------------------------------------------- idle */

// Takes the controls and the pointer away when nothing moves for a while and
// may() agrees
export function hideWhenIdle(stage, may) {
    let timer = 0;
    const wait = () => {
        clearTimeout(timer);
        timer = setTimeout(() => { if (may()) stage.classList.add('idle'); else wait(); }, IDLE_MS);
    };
    const wake = () => { stage.classList.remove('idle'); wait(); };
    for (const type of ['pointermove', 'pointerdown', 'focusin']) stage.addEventListener(type, wake);
    wake();
    return { wake, stop: () => clearTimeout(timer) };
}
