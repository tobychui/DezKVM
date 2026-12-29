/*
    theme-switch.js — light, dark or as the device does, for this browser only

    The pages have a switch with three slots below the account, the viewer has
    a button in its toolbar. Until somebody uses them the host settings count,
    see theme.js.
*/
import { h } from './util.js';
import { icon } from './icons.js';

const THEMES = { light: ['Light', 'sun'], dark: ['Dark', 'moon'], auto: ['System', 'contrast'] };

export function newThemeSwitch() {
    const slots = Object.entries(THEMES).map(([id, [name, symbol]]) => h('button', {
        value: id, title: name, 'aria-label': name, onclick: () => window.dezChooseTheme('page', id)
    }, icon(symbol, 15)));
    const draw = () => { for (const slot of slots) slot.setAttribute('aria-pressed', String(slot.value === window.dezTheme('page'))); };
    window.addEventListener('dez-theme', draw);
    draw();
    return h('div', { class: 'mn-theme', role: 'group', 'aria-label': 'Theme' }, slots);
}

export function newThemeButton() {
    const ids = Object.keys(THEMES), now = () => Math.max(0, ids.indexOf(window.dezTheme('viewer')));
    const el = h('button', {
        class: 'v-tool',
        onmousedown: e => e.preventDefault(), // the keys stay with the remote screen
        onclick: () => window.dezChooseTheme('viewer', ids[(now() + 1) % ids.length])
    });
    let shown = -1;
    function draw() {
        if (shown === now()) return;
        shown = now();
        const [name, symbol] = THEMES[ids[shown]];
        el.replaceChildren(icon(symbol));
        el.title = 'Theme: ' + name;
        el.setAttribute('aria-label', el.title);
    }
    window.addEventListener('dez-theme', draw);
    draw();
    return el;
}
