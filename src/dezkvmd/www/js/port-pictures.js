/*
    port-pictures.js — small pictures of the remote screens, for the pages
    that show several ports

    Each picture is asked for again some time after the last one has arrived,
    while its page is open and in front.
*/
import { h, setText, show } from './util.js';
import { live } from './live.js';
import { ports, portWorks, pictureProblem } from './ports.js';

const SETTLE_MS = 1000; // a new signal needs a moment to give a picture

function newPicture(uuid, everyMS, visible) {
    const img = h('img', { alt: '', hidden: true }), note = h('span', { class: 'pp-note' });
    let timer = 0, busy = false, key = '';
    const works = () => portWorks(ports.find(uuid), 'video');

    async function load() {
        clearTimeout(timer);
        if (busy || !visible() || document.hidden || !works()) return;
        busy = true;
        // The new one takes the place of the old one only after it has loaded
        const next = new Image();
        next.src = '/api/v1/screenshot/' + uuid + '?t=' + Date.now();
        const arrived = await next.decode().then(() => true, () => false);
        busy = false;
        if (arrived && works()) { img.src = next.src; show(img, true); }
        clearTimeout(timer);
        timer = setTimeout(load, arrived ? everyMS : Math.max(everyMS, 5000));
    }
    return {
        el: h('div', { class: 'pp' }, img, note), load,
        update(port) {
            const text = pictureProblem(port);
            setText(note, text);
            show(note, text !== '');
            if (!works()) show(img, false);
            const now = works() + ' ' + port.signal;
            if (now === key) return;
            const first = !key;
            key = now;
            clearTimeout(timer);
            timer = setTimeout(load, first ? 0 : SETTLE_MS);
        },
        stop() { clearTimeout(timer); }
    };
}

export function newPortPictures(everyMS) {
    const all = new Map();
    let on = false;
    const loadAll = () => { for (const p of all.values()) p.load(); };
    live.on('hello', loadAll);
    document.addEventListener('visibilitychange', loadAll);
    return {
        of(uuid) {
            if (!all.has(uuid)) all.set(uuid, newPicture(uuid, everyMS, () => on));
            return all.get(uuid);
        },
        remove(uuid) { if (all.has(uuid)) all.get(uuid).stop(); all.delete(uuid); },
        setVisible(now) { on = now; if (on) loadAll(); }
    };
}

// Keeps one element per port in box, in the order of the ports. make(uuid)
// returns { el, update(port) }. The pictures of ports that are gone go too.
export function newPortGrid(box, make, pictures) {
    const cards = new Map();
    return () => {
        for (const [uuid, card] of cards) {
            if (!ports.find(uuid)) { card.el.remove(); cards.delete(uuid); pictures.remove(uuid); }
        }
        ports.all.forEach((port, index) => {
            if (!cards.has(port.uuid)) cards.set(port.uuid, make(port.uuid));
            const card = cards.get(port.uuid);
            if (box.children[index] !== card.el) box.insertBefore(card.el, box.children[index] || null);
            card.update(port);
        });
    };
}
