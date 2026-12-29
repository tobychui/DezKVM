/*
    picture.js — the viewer for pictures: zoom, turn, slideshow and the other
    pictures of the folder. Nothing here changes the file.

    Mouse: the wheel zooms, dragging moves, a double click switches between
    the whole picture and its real size. Fingers do the same, and a swipe goes
    to the next picture.
    Keys: + − 0 1 zoom, R and Shift+R turn, H mirror, arrows and space the
    next picture, Home and End, S slideshow, F full screen
*/
import { h, show, setText, store, clamp, toast, toastError } from './util.js';
import { icon } from './icons.js';
import { control, change, downloadLink, Menu, choices, hideWhenIdle } from './player-parts.js';

const STEP = 1.25, LARGEST = 32, SMALLEST = 0.02;
const DRAWING_SIZE = 512;  // of an SVG picture that does not say one
const SWIPE = 60;
const WAIT_MS = 250;       // before it says that it loads
const SHOW_S = [3, 5, 10, 30];

export class PictureViewer {
    // vector: an SVG picture, sharp at every size
    constructor(viewer, vector) {
        Object.assign(this, { viewer, vector, kind: vector ? 'drawing' : 'picture', x: 0, y: 0, scale: 0, turn: 0, flip: 1, missed: 0 });
        this.area = h('div', { class: 'pv-area' });
        this.before = h('button', { class: 'pv-side left', type: 'button', title: 'Previous picture', 'aria-label': 'Previous picture', onclick: () => this.step(-1) }, icon('left', 22));
        this.after = h('button', { class: 'pv-side right', type: 'button', title: 'Next picture', 'aria-label': 'Next picture', onclick: () => this.step(1) }, icon('right', 22));
        this.strip = h('div', { class: 'pv-strip', role: 'group', 'aria-label': 'Pictures of this folder' });
        this.size = h('span', { class: 'pv-size' });
        this.percent = h('button', { class: 'mp-btn pv-percent', type: 'button', title: 'Real size (1)', onclick: () => { this.zoom(this.scale === 1 ? 0 : 1); this.el.focus({ preventScroll: true }); } });
        this.fitButton = control('fit', 'Whole picture', '0', () => this.zoom(0));
        this.slides = control('slides', 'Slideshow', 'S', () => { if (viewer.slides) this.showSlides(0); else this.slidesMenu.toggle(); });
        this.stripButton = control('strip', 'Pictures of this folder', '', () => this.showStrip(this.strip.hidden, true));
        this.copyButton = control('copy', 'Copy the picture', '', () => this.copy(), 'pv-more');
        this.save = downloadLink(viewer);
        this.full = control('full', 'Full screen', 'F', () => viewer.fullScreen());
        this.bar = h('div', { class: 'pv-bar' }, this.size,
            h('div', null, control('minus', 'Smaller', '−', () => this.zoom(this.now / STEP)), this.percent, control('plus', 'Larger', '+', () => this.zoom(this.now * STEP)), this.fitButton,
                h('i'), control('turnleft', 'Turn left', 'Shift+R', () => this.rotate(-90)), control('turnright', 'Turn right', 'R', () => this.rotate(90)), control('flip', 'Mirror', 'H', () => this.mirror(), 'pv-more')),
            h('div', null, this.slides, this.stripButton, this.copyButton, this.save.el, this.full));
        this.el = h('div', { class: 'mp pv', tabindex: '-1', role: 'group', 'aria-label': 'Picture' }, this.area, this.before, this.after, this.strip, this.bar);
        this.slidesMenu = new Menu(this.el, this.slides, close => [choices('Next picture after', SHOW_S.map(s => [s, s + ' s']), 0, s => { close(); this.showSlides(s); }, true)]);
        this.idle = hideWhenIdle(this.el, () => viewer.isFull && !this.slidesMenu.open && !this.bar.matches(':hover') && !this.strip.matches(':hover') && !this.el.querySelector(':focus-visible'));
        this.onFull = () => { change(this.full, viewer.isFull ? 'window' : 'full', viewer.isFull ? 'Leave full screen' : 'Full screen'); this.idle.wake(); this.draw(); };
        document.addEventListener('fullscreenchange', this.onFull);
        show(this.full, document.fullscreenEnabled);
        show(this.copyButton, !!(navigator.clipboard && navigator.clipboard.write && window.ClipboardItem));
        new ResizeObserver(() => this.draw()).observe(this.area);
        this.watchPointers();
        this.drawSlides();
    }

    /* --------------------------------------------------------- files */

    take(file) {
        const { viewer } = this, list = viewer.alike(), several = list.length > 1, at = list.indexOf(file);
        this.file = file;
        this.save.set();
        clearTimeout(this.timer);
        show(this.before, several);
        show(this.after, several);
        this.before.disabled = at <= 0;
        this.after.disabled = at < 0 || at === list.length - 1;
        show(this.stripButton, several);
        show(this.slides, several);
        if (this.list !== list) {
            this.list = list;
            this.showStrip(several && store.flag('dezkvm.viewer.strip', true));
        }
        this.markStrip();

        const img = h('img', { alt: file.name, draggable: 'false' });
        const late = setTimeout(() => { if (this.file === file) this.el.classList.add('waiting'); }, WAIT_MS);
        const here = () => { clearTimeout(late); return this.file === file && this.el.isConnected; };
        img.addEventListener('load', () => {
            if (!here()) return;
            this.el.classList.remove('waiting');
            this.missed = 0;
            this.img = img;
            // A drawing without a size of its own may have none here
            this.width = img.naturalWidth || DRAWING_SIZE;
            this.height = img.naturalHeight || DRAWING_SIZE;
            Object.assign(this, { x: 0, y: 0, scale: 0, turn: 0, flip: 1 });
            this.area.replaceChildren(img);
            setText(this.size, img.naturalWidth ? this.width + ' × ' + this.height : '');
            this.draw();
            this.loadNext();
        });
        img.addEventListener('error', () => {
            if (!here()) return;
            if (viewer.slides && ++this.missed < this.list.length && this.step(1, true)) return;
            viewer.failed('This browser cannot show this picture', 'Save it to open it with a program.');
        });
        img.src = viewer.url;
    }

    // Goes round at the end of a slideshow
    step(by, round) {
        const { list, viewer } = this, at = list.indexOf(this.file) + by, to = list[round ? (at + list.length) % list.length : at];
        if (!to || to === this.file) return false;
        this.going = true;
        viewer.load(to);
        return true;
    }

    loadNext() {
        const next = this.list[this.list.indexOf(this.file) + 1];
        // Only for somebody who goes through the pictures
        if (next && (this.going || this.viewer.slides)) { this.ahead = new Image(); this.ahead.src = this.viewer.addressOf(next); }
        if (this.viewer.slides) this.timer = setTimeout(() => this.step(1, true), this.viewer.slides * 1000);
    }

    close() {
        clearTimeout(this.timer);
        this.idle.stop();
        this.slidesMenu.close();
        this.file = this.ahead = null;
        if (this.seen) this.seen.disconnect();
        document.removeEventListener('fullscreenchange', this.onFull);
    }

    showSlides(seconds) {
        this.viewer.slides = seconds;
        clearTimeout(this.timer);
        if (seconds) this.timer = setTimeout(() => this.step(1, true), seconds * 1000);
        this.drawSlides();
    }
    drawSlides() { change(this.slides, this.viewer.slides ? 'pause' : 'slides', this.viewer.slides ? 'Stop the slideshow' : 'Slideshow', !!this.viewer.slides); }

    /* ---------------------------------------- zoom, move and turn */

    get turned() { return this.turn % 180 !== 0; }
    get fitting() {
        const { clientWidth, clientHeight } = this.area, edge = this.viewer.isFull ? 0 : 20;
        const [width, height] = this.turned ? [this.height, this.width] : [this.width, this.height];
        return Math.max(0.001, Math.min(this.vector ? LARGEST : 1, (clientWidth - edge) / width, (clientHeight - edge) / height));
    }
    get now() { return this.scale || this.fitting; }

    // 0 fits the picture into the window. The point at (x, y), measured from
    // the middle, stays where it is.
    zoom(to, x = 0, y = 0) {
        if (!this.img) return;
        const before = this.now;
        this.scale = to && clamp(to, Math.min(this.fitting, SMALLEST), LARGEST);
        const by = this.now / before;
        this.x = to ? x - (x - this.x) * by : 0;
        this.y = to ? y - (y - this.y) * by : 0;
        this.draw();
    }

    rotate(by) {
        this.turn = (this.turn + by * this.flip + 360) % 360;
        [this.x, this.y] = by > 0 ? [-this.y, this.x] : [this.y, -this.x];
        this.draw();
    }
    mirror() { this.flip = -this.flip; this.x = -this.x; this.draw(); }

    draw() {
        const { img, area, now } = this;
        if (!img || !area.clientWidth) return;
        const width = this.width * now, height = this.height * now, [w, high] = this.turned ? [height, width] : [width, height];
        const room = (size, space) => Math.max(0, (size - space) / 2);
        this.x = clamp(this.x, -room(w, area.clientWidth), room(w, area.clientWidth));
        this.y = clamp(this.y, -room(high, area.clientHeight), room(high, area.clientHeight));
        img.style.width = Math.max(1, width) + 'px';
        img.style.height = Math.max(1, height) + 'px';
        img.style.transform = `translate(-50%, -50%) translate(${this.x}px, ${this.y}px) scaleX(${this.flip}) rotate(${this.turn}deg)`;
        img.classList.toggle('pv-pixels', !this.vector && now >= 3);
        area.classList.toggle('pv-movable', w > area.clientWidth + 1 || high > area.clientHeight + 1);
        setText(this.percent, Math.round(now * 100) + ' %');
        this.fitButton.setAttribute('aria-pressed', String(!this.scale));
    }

    watchPointers() {
        const { area } = this, down = new Map();
        const fromMiddle = (x, y) => { const box = area.getBoundingClientRect(); return [x - box.left - box.width / 2, y - box.top - box.height / 2]; };
        const pair = () => { const [a, b] = [...down.values()]; return { far: Math.hypot(a.x - b.x, a.y - b.y) || 1, at: fromMiddle((a.x + b.x) / 2, (a.y + b.y) / 2) }; };
        let moved = 0, last = null;
        area.addEventListener('wheel', e => {
            e.preventDefault();
            const by = clamp(-e.deltaY * (e.deltaMode ? 40 : 1), -240, 240);
            this.zoom(this.now * Math.exp(by * 0.0012), ...fromMiddle(e.clientX, e.clientY));
        }, { passive: false });
        area.addEventListener('dblclick', e => this.zoom(this.scale ? 0 : Math.max(1, this.fitting * 2), ...fromMiddle(e.clientX, e.clientY)));
        area.addEventListener('pointerdown', e => {
            if (e.button) return;
            e.preventDefault();
            this.el.focus({ preventScroll: true });
            area.setPointerCapture(e.pointerId);
            down.set(e.pointerId, { x: e.clientX, y: e.clientY });
            if (down.size === 1) moved = 0;
            last = down.size === 2 ? pair() : null;
        });
        area.addEventListener('pointermove', e => {
            const point = down.get(e.pointerId);
            if (!point) return;
            const dx = e.clientX - point.x, dy = e.clientY - point.y;
            Object.assign(point, { x: e.clientX, y: e.clientY });
            if (down.size === 2 && last) {
                const now = pair();
                this.x += now.at[0] - last.at[0];
                this.y += now.at[1] - last.at[1];
                this.zoom(this.now * now.far / last.far, ...now.at);
                last = now;
                moved = NaN; // two fingers do not swipe
            } else if (down.size === 1) {
                moved += dx;
                this.x += dx;
                this.y += dy;
                this.draw();
            }
        });
        area.addEventListener('lostpointercapture', e => {
            down.delete(e.pointerId);
            last = null;
            if (!down.size && e.pointerType === 'touch' && !area.classList.contains('pv-movable') && Math.abs(moved) > SWIPE) this.step(moved < 0 ? 1 : -1);
        });
    }

    // As it is seen now, turned and mirrored
    async copy() {
        const { img, width, height } = this;
        if (!img) return;
        const [w, high] = this.turned ? [height, width] : [width, height], canvas = h('canvas', { width: w, height: high }), pen = canvas.getContext('2d');
        pen.translate(w / 2, high / 2);
        pen.scale(this.flip, 1);
        pen.rotate(this.turn * Math.PI / 180);
        pen.drawImage(img, -width / 2, -height / 2, width, height);
        try {
            const blob = new Promise((resolve, reject) => canvas.toBlob(b => b ? resolve(b) : reject(new Error('The picture is too large to be copied.')), 'image/png'));
            await navigator.clipboard.write([new ClipboardItem({ 'image/png': blob })]);
            toast('Picture copied');
        } catch (err) { toastError(err.name === 'NotAllowedError' ? new Error('The browser does not allow copying pictures here.') : err); }
    }

    /* ------------------------------------------ the other pictures */

    showStrip(on, chosen) {
        if (chosen) store.set('dezkvm.viewer.strip', on);
        show(this.strip, on);
        this.stripButton.setAttribute('aria-pressed', String(on));
        if (!on || this.drawn === this.list) { this.markStrip(); return; }
        this.drawn = this.list;
        if (this.seen) this.seen.disconnect();
        // The host makes the small pictures. It gets one question at a time, and
        // only for those that can be seen.
        const wanted = [];
        let busy = false;
        const next = () => {
            const part = !busy && wanted.shift();
            if (!part || !this.file) return;
            busy = true;
            const small = h('img', { alt: '', draggable: 'false' }), done = () => { busy = false; next(); };
            small.addEventListener('load', () => { part.replaceChildren(small); done(); });
            small.addEventListener('error', done);
            small.src = this.viewer.thumb(part.file);
        };
        this.seen = new IntersectionObserver(entries => {
            for (const { target, isIntersecting } of entries) {
                const at = wanted.indexOf(target);
                if (isIntersecting && !target.asked) { target.asked = true; wanted.push(target); } else if (!isIntersecting && at >= 0) { target.asked = false; wanted.splice(at, 1); }
            }
            next();
        }, { root: this.strip, rootMargin: '0px 60px' });
        this.strip.replaceChildren(...this.list.map(file => {
            const part = h('button', { type: 'button', title: file.name, 'aria-label': file.name, onclick: () => { if (file !== this.file) this.viewer.load(file); this.el.focus({ preventScroll: true }); } });
            part.innerHTML = window.DezFileIcons.svg(file, 26);
            part.file = file;
            if (window.DezFileIcons.isThumbable(file)) this.seen.observe(part);
            return part;
        }));
        this.markStrip();
    }

    markStrip() {
        if (this.strip.hidden || !this.file) return;
        for (const part of this.strip.children) {
            if (part.file !== this.file) { part.removeAttribute('aria-current'); continue; }
            part.setAttribute('aria-current', 'true');
            this.strip.scrollLeft = part.offsetLeft - this.strip.clientWidth / 2 + part.offsetWidth / 2;
        }
    }

    key(e) {
        const name = e.key.length === 1 ? e.key.toLowerCase() : e.key;
        if (this.slidesMenu.open) {
            if (name === 'Escape') this.slidesMenu.close();
            return name === 'Escape' || this.slidesMenu.move(name);
        }
        if ((name === ' ' || name === 'Enter') && e.target.closest && e.target.closest('button, a')) return false;
        const act = {
            '+': () => this.zoom(this.now * STEP), '=': () => this.zoom(this.now * STEP), '-': () => this.zoom(this.now / STEP), _: () => this.zoom(this.now / STEP),
            0: () => this.zoom(0), 1: () => this.zoom(1), r: () => this.rotate(e.shiftKey ? -90 : 90), h: () => this.mirror(), f: () => this.viewer.fullScreen(),
            s: () => { if (this.viewer.slides) this.showSlides(0); else if (this.list.length > 1) this.showSlides(5); },
            ArrowLeft: () => this.step(-1), ArrowRight: () => this.step(1), ' ': () => this.step(1),
            Home: () => { if (this.list[0] !== this.file) this.viewer.load(this.list[0]); }, End: () => { const last = this.list[this.list.length - 1]; if (last !== this.file) this.viewer.load(last); }
        }[name];
        if (!act) return false;
        act();
        this.idle.wake();
        return true;
    }
}
