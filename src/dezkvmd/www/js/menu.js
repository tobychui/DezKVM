/*
    menu.js — the menu at the left of all pages. It can be narrowed to its
    icons. In a small window it comes in over the page.
*/
import { h, show, setText, store } from './util.js';
import { icon } from './icons.js';
import { account, host, ports } from './ports.js';
import { approvals } from './approvals.js';
import { terminals } from './terminal.js';
import { uploads } from './uploads.js';
import { newThemeSwitch } from './theme-switch.js';

const admin = () => account.administration;
const people = () => ports.all.reduce((sum, p) => sum + (p.people || []).length + (p.control.agent ? 1 : 0), 0);

// address, name, icon, number behind it, who sees it
const GROUPS = [
    ['Workspace', [
        ['', 'Overview', 'overview'],
        ['ports', 'KVM ports', 'screen', () => ports.all.length],
        ['multi', 'Multi-view', 'multi'],
        ['sessions', 'Active sessions', 'people', people]
    ]],
    ['Tools', [
        ['library', 'Image library', 'disc', () => uploads.all.filter(u => !u.over && u.to !== 'files').length, () => account.mayAnywhere('power')],
        ['terminal', 'Terminal', 'terminal', () => terminals.all.length, () => account.terminal],
        ['agents', 'AI agents', 'robot', () => approvals.count],
        ['keys', 'API keys', 'key']
    ]],
    ['Management', [
        ['health', 'System health', 'pulse', null, admin],
        ['activity', 'Activity logs', 'log'],
        ['settings', 'Settings', 'gear', null, admin]
    ]]
];

export function newMenu(logout) {
    const entries = [];
    const entry = ([to, name, symbol, count, may = () => true]) => {
        const number = h('span', { class: 'mn-count' });
        const link = h('a', { class: 'mn-item', href: '#/' + to, title: name }, icon(symbol, 17), h('span', { class: 'mn-text' }, name), number);
        entries.push({ to, link, number, count, may });
        return link;
    };
    const groups = GROUPS.map(([title, list]) => h('div', { class: 'mn-group' }, h('h2', null, title), list.map(entry)));

    const name = h('span', { class: 'mn-text' });
    const narrow = h('button', { class: 'v-icon-btn', onclick: () => { store.set('dezkvm.narrowMenu', !el.classList.contains('narrow')); draw(); } }, icon('sidebar', 17));
    const backText = h('span', { class: 'mn-text' });
    const back = h('a', { class: 'mn-item mn-back' }, icon('left', 17), backText);

    // The account at the bottom, with a small menu of its own
    const userName = h('b'), userRole = h('small');
    const who = h('button', { class: 'mn-user', 'aria-haspopup': 'true', onclick: () => openAccount(own.hidden) }, icon('person', 20),
        h('span', { class: 'mn-text' }, userName, userRole), icon('updown', 14));
    const own = h('div', { class: 'mn-own v-box v-menu', hidden: true },
        h('a', { class: 'v-menu-item', href: '#/account' }, icon('person', 16), 'Your account'),
        h('button', { class: 'v-menu-item', onclick: logout }, icon('logout', 16), 'Log out'));
    function openAccount(on) {
        show(own, on);
        who.setAttribute('aria-expanded', String(on));
        if (on) own.firstElementChild.focus();
    }
    document.addEventListener('pointerdown', e => { if (!own.contains(e.target) && !who.contains(e.target)) openAccount(false); }, true);
    own.addEventListener('keydown', e => { if (e.key === 'Escape') { openAccount(false); who.focus(); } });
    own.addEventListener('click', () => openAccount(false));

    const el = h('nav', { id: 'menu', 'aria-label': 'Menu' },
        h('div', { class: 'mn-top' }, h('a', { class: 'mn-host', href: '#/' }, h('img', { src: '/img/logo.svg', alt: 'DezKVM' }), name), narrow),
        h('div', { class: 'mn-list' }, back, groups),
        h('div', { class: 'mn-bottom' }, own, who, newThemeSwitch()));

    // The small window: a bar on top with the button for the menu
    const place = h('b');
    const bar = h('header', { id: 'topbar' }, h('button', { class: 'v-icon-btn', title: 'Menu', 'aria-label': 'Menu', onclick: () => open(true) }, icon('menu', 20)), place);
    const shade = h('div', { class: 'mn-shade', onclick: () => open(false) });
    function open(on) {
        el.classList.toggle('open', on);
        shade.classList.toggle('open', on);
        if (on) (el.querySelector('[aria-current]') || el.querySelector('a')).focus();
    }
    el.addEventListener('click', e => { if (e.target.closest('a')) open(false); });
    el.addEventListener('keydown', e => { if (e.key === 'Escape') open(false); });

    let current = '', below = '';
    function draw() {
        const small = store.flag('dezkvm.narrowMenu', false);
        el.classList.toggle('narrow', small);
        narrow.title = small ? 'Wide menu' : 'Narrow menu';
        narrow.setAttribute('aria-label', narrow.title);
        setText(name, host.name || 'DezKVM');
        setText(userName, account.name);
        setText(userRole, account.administration ? 'Admin account' : 'Operator');
        who.title = account.name;
        for (const { to, link, number, count, may } of entries) {
            show(link, may());
            if (to === current) link.setAttribute('aria-current', 'page'); else link.removeAttribute('aria-current');
            const n = count ? count() : 0;
            setText(number, n ? String(n) : '');
            show(number, n > 0);
            number.classList.toggle('asks', to === 'agents'); // somebody has to answer
        }
        show(back, !!below);
        if (below) {
            const port = ports.find(below.slice(5));
            back.href = '#/' + below;
            back.title = 'Back to ' + (port ? port.name : 'the port');
            setText(backText, back.title);
        }
    }
    return {
        el, bar, shade, draw,
        // now is the open page, session the address of a viewer below it
        set(now, title, session) {
            [current, below] = [now, session];
            setText(place, title);
            open(false);
            draw();
        }
    };
}
