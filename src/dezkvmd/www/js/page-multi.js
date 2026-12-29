/*
    page-multi.js — the screens of all ports side by side. They are pictures
    that follow each other, not a stream: nobody loses the port to them.
*/
import { h, setText, show, store, toastError } from './util.js';
import { icon } from './icons.js';
import { ports, canConnect, PORT_STATES } from './ports.js';
import { newPage } from './page.js';
import { newPortPictures, newPortGrid } from './port-pictures.js';
import { usedBy, noPorts } from './page-ports.js';

const PICTURE_MS = 500; // after the last one
const pictures = newPortPictures(PICTURE_MS);

function newScreen(uuid) {
    const picture = pictures.of(uuid);
    const dot = h('span', { class: 'status-dot' }), name = h('b'), users = h('span');
    const el = h('a', { class: 'mv-screen' }, picture.el, h('span', { class: 'mv-name' }, dot, name, users));
    return {
        el,
        update(port) {
            picture.update(port);
            if (canConnect(port)) el.href = '#/port/' + uuid; else el.removeAttribute('href');
            dot.className = 'status-dot ' + PORT_STATES[port.state].dot;
            setText(name, port.name);
            setText(users, usedBy(port));
        }
    };
}

export const multiPage = {
    title: 'Multi-view',
    build() {
        const grid = h('div', { class: 'mv' }), none = h('p', { class: 'v-note', hidden: true });
        const columns = ['auto', '1', '2', '3', '4'].map(n => h('button', { value: n, onclick: () => { store.set('dezkvm.multiColumns', n); arrange(); } }, n === 'auto' ? 'Auto' : n));
        function arrange() {
            const chosen = store.get('dezkvm.multiColumns', 'auto');
            for (const b of columns) b.setAttribute('aria-pressed', String(b.value === chosen));
            // As many as make the screens large
            const n = ports.all.length || 1, auto = window.innerWidth < 760 ? 1 : Math.ceil(Math.sqrt(n));
            grid.style.setProperty('--columns', chosen === 'auto' ? auto : chosen);
        }
        const drawScreens = newPortGrid(grid, newScreen, pictures);
        const draw = () => {
            if (!ports.loaded) return;
            show(none, !ports.all.length);
            setText(none, noPorts());
            drawScreens();
            arrange();
        };
        ports.onChange(draw);
        window.addEventListener('resize', arrange);
        draw();
        arrange();
        const full = h('button', { class: 'v-icon-btn', title: 'Full screen', 'aria-label': 'Full screen', onclick: () => grid.requestFullscreen().catch(toastError) }, icon('full', 17));
        const page = newPage(this.title, h('div', { class: 'pg-actions' }, h('span', { class: 'v-quiet' }, 'Columns'), h('div', { class: 'v-switch', role: 'group', 'aria-label': 'Columns' }, columns), full), grid, none);
        return page.el;
    },
    setVisible: pictures.setVisible
};
