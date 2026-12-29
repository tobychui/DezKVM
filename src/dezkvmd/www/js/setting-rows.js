/*
    setting-rows.js — the kinds of rows in the setting panels of the viewer

    Each kind returns { el, update() }. get reads the value, set stores it.
*/
import { h, setText } from './util.js';

export function toggle(text, hint, get, set) {
    const box = h('input', { type: 'checkbox', role: 'switch', onchange: () => set(box.checked) });
    return {
        el: h('label', { class: 'v-toggle' }, h('span', null, text, hint && h('small', null, hint)), box),
        update() { box.checked = !!get(); }
    };
}

export function segments(text, options, get, set) { // options: value -> name
    const buttons = Object.entries(options).map(([value, name]) => {
        const b = h('button', { onclick: () => set(value) }, name);
        b.value = value;
        return b;
    });
    return {
        el: h('div', { class: 'v-setting' }, text, h('div', { class: 'v-switch', role: 'group', 'aria-label': text }, buttons)),
        update() { for (const b of buttons) b.setAttribute('aria-pressed', String(b.value === String(get()))); }
    };
}

export function slider(text, min, max, step, unit, get, set, live) {
    const value = h('output');
    const range = h('input', { type: 'range', min, max, step, 'aria-label': text });
    const label = () => setText(value, range.value + unit);
    range.addEventListener('input', () => { label(); if (live) live(Number(range.value)); });
    range.addEventListener('change', () => { if (set) set(Number(range.value)); });
    return {
        el: h('label', { class: 'v-setting' }, text, h('span', { class: 'v-row' }, range, value)),
        update() { if (document.activeElement !== range || !range.matches(':active')) range.value = get(); label(); }
    };
}

export const heading = text => ({ el: h('h3', null, text), update() {} });

// A row that never changes
export const fixed = el => ({ el, update() {} });
