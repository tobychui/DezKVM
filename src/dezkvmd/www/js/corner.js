/*
    corner.js — the messages in the upper right corner of the viewer

    Uploads, copies and image writes of the port have a card each. The cards
    are below the toolbar, or below its open window, and lie over everything
    else, so nothing changes its size for them. Short messages (toast) come
    below the cards. Over an open panel the cards are only one line high.
*/
import { h } from './util.js';
import { icon } from './icons.js';
import { jobs, jobOver, newJobList } from './jobs.js';
import { newFileUploadList } from './file-uploads.js';

const WIDTH = 340, GAP = 8;
const CARD_HEIGHT = 110; // about, of one that is not small
const LINE_HEIGHT = 60;  // of a short message
const KEEP_MS = 10000;   // how long a card says that all went well

export class Corner {
    constructor(viewer) {
        this.viewer = viewer;
        this.choice = null; // small or not, when the user chose
        this.ended = new Map(); // the jobs that ended while this page was open
        this.toggle = h('button', { class: 'job-end job-size', type: 'button', onclick: () => { this.choice = !this.small; this.place(); } });
        this.el = h('div', { class: 'v-corner', role: 'region', 'aria-label': 'Uploads and copies' });
        jobs.onEnd(job => { this.ended.set(job.id, Date.now()); this.draw(); });
        new ResizeObserver(() => this.place()).observe(this.el);
    }

    open(uuid) {
        const atDrive = () => this.viewer.panel === 'drive', recent = since => Date.now() - since < KEEP_MS;
        this.uuid = uuid;
        this.jobs = newJobList(job => {
            if (!job.ports.includes(uuid)) return false;
            if (!jobOver(job)) return true;
            const since = this.ended.get(job.id);
            // What failed some time ago is a matter for those who look at the drive
            return job.state === 'failed' ? since !== undefined || atDrive() : recent(since);
        }, 3);
        this.uploads = newFileUploadList(uuid, {
            group: group => !group.endedAt || group.failed || recent(group.endedAt),
            begun: atDrive
        });
        this.el.replaceChildren(this.uploads.el, this.jobs.el);
        this.draw();
    }

    close() {
        if (this.uploads) this.uploads.close();
        this.uploads = this.jobs = null;
        this.uuid = '';
        this.el.replaceChildren();
        this.place();
    }

    draw() {
        if (!this.uploads) return;
        this.uploads.draw();
        this.jobs.draw();
        this.place();
    }

    // Every second. Nothing goes away while somebody points at it.
    tick() {
        if (this.el.querySelector('.good') && !this.el.matches(':hover, :focus-within')) this.draw();
    }

    // The drive panel opens
    atDrive() { if (this.uploads) this.uploads.fresh(); }

    place() {
        const { viewer, el } = this, page = document.documentElement.style, here = !viewer.el.hidden && !viewer.el.inert;
        jobs.inSight = here ? this.uuid : '';
        if (!here) {
            page.removeProperty('--corner-top');
            page.removeProperty('--corner-right');
            return;
        }
        const { innerWidth, innerHeight } = window, edge = innerWidth <= 760 ? 8 : 16, width = Math.min(WIDTH, innerWidth - 2 * edge);
        const cards = el.querySelectorAll('.job').length;
        let top = edge, right = edge;
        if (!viewer.top.hidden) top = viewer.top.getBoundingClientRect().bottom + GAP;

        const open = Object.values(viewer.popovers).find(p => !p.el.hidden), box = open && open.el.getBoundingClientRect();
        if (box && box.right > innerWidth - right - width) {
            const need = Math.max(cards && el.offsetHeight, LINE_HEIGHT);
            if (box.bottom + GAP + need <= innerHeight - edge) top = box.bottom + GAP;
            else if (box.left - GAP - width >= edge) right = innerWidth - box.left + GAP;
            else top = Math.max(top, innerHeight - edge - need);
        }

        const panel = viewer.panelBox.getBoundingClientRect(); // 0 while it is closed
        const covers = panel.right > innerWidth - right - width && panel.top < top + cards * CARD_HEIGHT;
        this.small = this.choice ?? covers;
        el.classList.toggle('small', this.small);
        const running = el.querySelector('.job:not(.good, .bad) > header');
        if (!running) this.toggle.remove();
        else if (this.toggle.parentElement !== running) running.insertBefore(this.toggle, running.lastElementChild);
        if (this.drawn !== this.small) {
            this.drawn = this.small;
            this.toggle.replaceChildren(icon(this.small ? 'down' : 'up', 14));
            this.toggle.title = this.small ? 'Show more' : 'Show less';
            this.toggle.setAttribute('aria-label', this.toggle.title);
        }

        const room = Math.max(LINE_HEIGHT, innerHeight - top - edge);
        Object.assign(el.style, { top: top + 'px', right: right + 'px', width: width + 'px', maxHeight: room + 'px' });
        el.style.overflowY = el.scrollHeight > room + 1 ? 'auto' : '';
        const below = cards ? top + el.offsetHeight + GAP : top;
        page.setProperty('--corner-top', Math.min(below, innerHeight - edge - LINE_HEIGHT) + 'px');
        page.setProperty('--corner-right', right + 'px');
    }
}
