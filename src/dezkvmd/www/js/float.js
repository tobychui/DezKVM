/*
    float.js — windows that float over the overview and the viewer

    They can be moved by the title bar, resized at every edge, maximized and
    hidden. A hidden window goes on working, its owner brings it back.
*/
import { h, show, clamp } from './util.js';
import { icon } from './icons.js';

const MIN_WIDTH = 340, MIN_HEIGHT = 180;
const IN_SIGHT = 130; // as much of the title bar stays in the browser window
const TITLE_HEIGHT = 38;
const CASCADE = 28;
const EDGES = ['n', 'e', 's', 'w', 'ne', 'se', 'sw', 'nw'];

const open = new Set();
let highest = 0, placed = 0;

const button = (name, title, onclick) =>
    h('button', { class: 'v-icon-btn', title, 'aria-label': title, onclick }, icon(name, 16));

// Calls move(dx, dy) until the pointer is released, then done()
function follow(e, move, done) {
    if (e.button) return;
    e.preventDefault();
    const el = e.currentTarget;
    el.setPointerCapture(e.pointerId);
    const onMove = m => move(m.clientX - e.clientX, m.clientY - e.clientY);
    el.addEventListener('pointermove', onMove);
    el.addEventListener('lostpointercapture', () => { el.removeEventListener('pointermove', onMove); done(); }, { once: true });
}

function firstPlace(width, height) {
    width = Math.min(width, window.innerWidth - 24);
    height = Math.min(height, window.innerHeight - 100);
    const step = CASCADE * (placed++ % 6);
    return {
        x: Math.max(12, Math.round((window.innerWidth - width) / 2) + step),
        y: Math.max(12, Math.round((window.innerHeight - height) / 2) - 40 + step),
        width, height
    };
}

export class FloatWindow {
    // place: { x, y, width, height, max, hidden } of an earlier window.
    // onClose is asked instead of closing the window, onHide and onChange, for
    // every new place, are told.
    constructor({ title, symbol, width = 760, height = 460, place, kind = '', onClose, onHide = () => {}, onChange = () => {} }) {
        this.place = place || firstPlace(width, height);
        this.onHide = onHide;
        this.onChange = onChange;
        this.status = h('span', { class: 'v-float-status' });
        this.maxButton = h('span', { class: 'v-float-max' });
        this.header = h('header', { onpointerdown: e => this.move(e), ondblclick: e => { if (!e.target.closest('button')) this.maximize(!this.place.max); } },
            icon(symbol, 16), h('h2', null, title), this.status,
            button('minus', 'Hide', () => this.hide()), this.maxButton,
            button('close', 'Close', onClose || (() => this.remove())));
        this.body = h('div', { class: 'v-float-body' });
        this.el = h('section', { class: 'v-float ' + kind, role: 'dialog', 'aria-label': title, onpointerdown: () => this.raise() },
            this.header, this.body, EDGES.map(edge => h('i', { class: 'v-grip ' + edge, onpointerdown: e => this.resize(e, edge) })));
        open.add(this);
        document.getElementById('windows').append(this.el);
        this.drawMax();
        this.draw();
        this.raise();
    }

    get hidden() { return !!this.place.hidden; }

    draw() {
        const p = this.place;
        p.width = clamp(p.width, MIN_WIDTH, Math.max(MIN_WIDTH, window.innerWidth));
        p.height = clamp(p.height, MIN_HEIGHT, Math.max(MIN_HEIGHT, window.innerHeight));
        p.x = clamp(p.x, IN_SIGHT - p.width, window.innerWidth - IN_SIGHT);
        p.y = clamp(p.y, 0, Math.max(0, window.innerHeight - TITLE_HEIGHT));
        for (const [side, value] of [['left', p.x], ['top', p.y], ['width', p.width], ['height', p.height]]) this.el.style[side] = value + 'px';
        this.el.classList.toggle('max', !!p.max);
        show(this.el, !p.hidden);
    }

    drawMax() {
        const { max } = this.place;
        this.maxButton.replaceChildren(button(max ? 'restore' : 'max', max ? 'Restore' : 'Maximize', () => this.maximize(!max)));
    }

    change(what) {
        Object.assign(this.place, what);
        this.draw();
        this.onChange();
    }

    move(e) {
        if (e.target.closest('button') || this.place.max) return;
        const { x, y } = this.place;
        follow(e, (dx, dy) => { this.place.x = x + dx; this.place.y = y + dy; this.draw(); }, this.onChange);
    }

    resize(e, edge) {
        const { x, y, width, height } = this.place;
        follow(e, (dx, dy) => {
            const p = this.place;
            if (edge.includes('e')) p.width = Math.max(MIN_WIDTH, width + dx);
            if (edge.includes('s')) p.height = Math.max(MIN_HEIGHT, height + dy);
            if (edge.includes('w')) { p.width = Math.max(MIN_WIDTH, width - dx); p.x = x + width - p.width; }
            if (edge.includes('n')) { p.height = Math.max(MIN_HEIGHT, height - Math.max(dy, -y)); p.y = y + height - p.height; }
            this.draw();
        }, this.onChange);
    }

    maximize(max) { this.change({ max }); this.drawMax(); }
    hide() { this.change({ hidden: true }); this.onHide(); }

    // Brings the window back, in front of the others
    show() {
        this.change({ hidden: false });
        this.raise();
    }

    get level() { return Number(this.el.style.zIndex); }
    raise() { if (!highest || this.level !== highest) this.el.style.zIndex = ++highest; }

    remove() {
        open.delete(this);
        this.el.remove();
    }
}

window.addEventListener('resize', () => { for (const w of open) w.draw(); });

// A click into a frame of a window does not reach the page, but takes the focus
window.addEventListener('blur', () => {
    for (const w of open) if (w.body.contains(document.activeElement)) w.raise();
});
