/*
    file-uploads.js — files on their way into folders of a USB drive

    Files that are added together are a group with one card. What did not arrive
    completely stays on the drive for a week. It goes on when the same file is
    added to the same folder again, or is chosen on its card.
*/
import { h, api, setText, show, toast, toastError, confirmBox, openModal, closeModal, formatBytes, formatSpeed } from './util.js';
import { icon } from './icons.js';
import { ports, account } from './ports.js';
import { withKVM } from './drives.js';
import { uploads, uploadText, timeLeft, Meter, TOGETHER } from './uploads.js';
import { jobs } from './jobs.js';

const NAMES_SHOWN = 6;
const BRIEF = 32 << 20;
const LOOK_AGAIN_MS = 5000; // while another window sends

let groups = []; // the newest first
const listeners = new Set(), arrivedListeners = new Set();
const changed = () => listeners.forEach(fn => fn());

const files = n => n + (n === 1 ? ' file' : ' files');
const sentence = text => text ? text[0].toUpperCase() + text.slice(1) + (/[.!?]$/.test(text) ? '' : '.') : '';
const lower = text => text[0].toLowerCase() + text.slice(1);
const day = date => new Date(date).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric' });
const place = (port, folder) => (ports.find(port) || { name: 'A port that is gone' }).name + ' · USB drive' + (folder === '/' ? '' : ' ' + folder);

/* -------------------------------------------------------------- groups */

class Group {
    constructor(port, folder, skipped) {
        Object.assign(this, { port, folder, skipped, all: [], ended: false, endedAt: 0, failed: false, meter: new Meter(), known: 0 });
    }
    get title() { return this.all[0].name + (this.all.length > 1 ? ' and ' + (this.all.length - 1) + ' more' : ''); }

    // Adds up what the uploads say
    count() {
        const now = { size: 0, written: 0, done: 0, failed: [], paused: 0, waiting: 0, running: [], current: null };
        for (const u of this.all) {
            now.size += u.size;
            if (u.state === 'done') now.done++;
            else if (u.state === 'failed') now.failed.push(u);
            else if (u.state === 'paused') now.paused++;
            else if (u.state === 'waiting') now.waiting++;
            else if (u.running) now.running.push(u);
            // A file that is compared or checked is on the drive already
            now.written += ['done', 'checking'].includes(u.state) ? u.size : u.state === 'sending' ? u.done : Math.min(u.confirmed * u.chunk, u.size);
        }
        now.current = now.running.reduce((largest, u) => (largest && largest.size >= u.size ? largest : u), null);
        now.over = now.done + now.failed.length === this.all.length;
        return now;
    }

    follow() {
        const now = this.count(), { current } = now;
        // The check of a small file is over at once, that of a large one is not
        if (current && (['connecting', 'sending'].includes(current.state) || current.state === 'checking' && current.size < BRIEF)) this.meter.add(now.written);
        else this.meter = new Meter();
        if (now.done > this.known) arrivedListeners.forEach(fn => fn(this.port));
        this.known = now.done;
        if (now.over && !this.ended) {
            this.ended = true;
            this.endedAt = Date.now();
            this.failed = now.failed.length > 0;
            if (this.port === jobs.inSight) return; // its card says it
            if (this.failed) toast(now.failed.length === 1 ? now.failed[0].name + ' was not uploaded: ' + now.failed[0].error
                : files(now.failed.length) + ' were not uploaded', 'error', 10000);
            else toast(this.title + (now.done === 1 ? ' is' : ' are') + ' on the USB drive, complete and checked', 'success', 6000);
        }
    }

    // The others first, or they would start now
    pause() {
        const open = this.all.filter(u => !u.over && u.state !== 'paused');
        open.filter(u => u.state === 'waiting').forEach(u => u.set('paused'));
        open.filter(u => u.state !== 'paused').forEach(u => u.pause());
    }
    resume() {
        this.ended = false;
        this.endedAt = 0;
        this.all.filter(u => u.state === 'paused' || u.state === 'failed').forEach(u => u.resume());
    }
    async stop() {
        this.pause();
        const open = this.all.filter(u => u.state !== 'done');
        remove(this);
        // While the drive is away, what is on it cannot be deleted
        const results = await Promise.allSettled(open.map(u => u.cancel()));
        const problem = results.find(r => r.status === 'rejected' && r.reason.status !== 503);
        if (problem) toastError(problem.reason);
        arrivedListeners.forEach(fn => fn(this.port));
    }
}

function remove(group) {
    group.all.filter(u => u.state === 'failed').forEach(uploads.drop);
    groups = groups.filter(g => g !== group);
    changed();
}

uploads.onChange(() => {
    groups.forEach(g => g.follow());
    changed();
});

/* -------------------------------------------------------- adding files */

// Asks what to do with files that exist. null means nothing at all.
function askAboutExisting(names, count) {
    return new Promise(resolve => {
        let answer = null;
        const choices = [['skip', 'Skip, the files on the drive stay'], ['replace', 'Replace the files on the drive'], ['keep', 'Keep both, the new ones get a number']];
        const box = h('form', { class: 'ui tiny modal', role: 'dialog', 'aria-label': 'Some files exist already' },
            h('div', { class: 'header' }, count === 1 ? 'This file exists already' : count + ' files exist already'),
            h('div', { class: 'content up-ask' }, h('ul', null, names.map(name => h('li', null, name)), count > names.length && h('li', null, 'and ' + (count - names.length) + ' more')),
                choices.map(([value, text], i) => h('label', { class: 'v-check' }, h('input', { type: 'radio', name: 'existing', value, checked: i === 0 }), text))),
            h('div', { class: 'actions' }, h('button', { class: 'ui basic button cancel', type: 'button' }, 'Cancel'),
                h('button', { class: 'ui primary button', type: 'submit' }, 'Continue')));
        box.addEventListener('submit', e => { e.preventDefault(); answer = box.elements.existing.value; closeModal(box); });
        openModal(box, { onHidden: () => { resolve(answer); setTimeout(() => box.remove()); } });
    });
}

const unfinished = async port => (await api('GET', '/api/v1/storage/' + port + '/uploads')).uploads;

export async function uploadFiles(port, folder, list) {
    const mine = u => uploads.all.some(o => o.to === 'files' && o.port === port && o.folder === folder && o.name === u.name && !o.over);
    const twice = list.filter(mine);
    if (twice.length) toast((twice.length === 1 ? twice[0].name + ' is' : files(twice.length) + ' are') + ' being uploaded already.', 'warning');
    list = list.filter(file => !mine(file));
    if (!list.length) return;

    const [there, begun] = await Promise.all([api('GET', '/api/v1/storage/' + port + '/files?path=' + encodeURIComponent(folder)), unfinished(port)]);
    const jobs = list.map(file => ({ file,
        id: (begun.find(b => b.folder === folder && b.name === file.name && b.size === file.size && !b.active) || {}).id || '' }));
    // Most file systems of USB drives take a.txt and A.txt for the same
    const names = new Set(there.map(entry => entry.name.toLowerCase()));
    const existing = jobs.filter(job => !job.id && names.has(job.file.name.toLowerCase()));
    let choice = '';
    if (existing.length) {
        choice = await askAboutExisting(existing.slice(0, NAMES_SHOWN).map(job => job.file.name), existing.length);
        if (!choice) return;
    }
    const wanted = choice === 'skip' ? jobs.filter(job => !existing.includes(job)) : jobs;
    if (wanted.length) start(port, folder, wanted.map(job => ({ ...job, replace: choice === 'replace' && existing.includes(job) })), jobs.length - wanted.length);
}

function start(port, folder, list, skipped = 0) {
    groups = groups.filter(g => g.port !== port || !g.ended || g.failed); // the last success is old news
    const group = new Group(port, folder, skipped);
    groups = [group, ...groups];
    group.all = list.map(({ file, id, replace }) => uploads.add(file, { to: 'files', port, folder, id, replace }));
    changed();
}

function goOn(port, begun) {
    const input = h('input', { type: 'file', onchange: () => {
        const [file] = input.files;
        if (file.size === begun.size) start(port, begun.folder, [{ file, id: begun.id }]);
        else toast('This is another file. The upload needs one with ' + begun.size.toLocaleString('en-GB') + ' bytes.', 'error');
    } });
    input.click();
}

/* --------------------------------------------------------------- cards */

const button = (text, onclick) => h('button', { class: 'job-end', onclick }, text);

function closeButton(title, onclick) {
    const el = h('button', { class: 'job-end', title, 'aria-label': title, onclick }, icon('close', 14));
    el.dataset.ended = 'true';
    return el;
}

function groupText(group, now) {
    const { all, meter } = group;
    if (all.length === 1) return uploadText(all[0]);
    const parts = [now.done + ' of ' + files(all.length)];
    if (now.size) parts.push(Math.floor(now.written / now.size * 100) + '% of ' + formatBytes(now.size) + ' is on the USB drive');
    if (!now.current) return [now.paused ? 'Paused' : 'Uploading', ...parts].join(' · ');
    if (now.current.state === 'lost' || now.current.state === 'away') return uploadText(now.current);
    if (meter.speed) parts.push(formatSpeed(meter.speed), timeLeft((now.size - now.written) / meter.speed));
    return ['Uploading', ...parts].filter(Boolean).join(' · ');
}

function resultText(group, now) {
    const parts = [];
    if (now.done) parts.push(files(now.done) + (now.done === 1 ? ' is' : ' are') + ' on the drive, complete and checked');
    if (now.failed.length) parts.push(group.all.length === 1 ? 'Failed: ' + now.failed[0].error : files(now.failed.length) + ' did not arrive');
    if (group.skipped) parts.push(files(group.skipped) + ' existed already');
    return parts.map(sentence).join(' ');
}

function newGroupCard(group) {
    const title = h('b'), where = h('small'), bar = h('progress', { max: 1 }), text = h('p', { role: 'status' }), brief = h('span', { class: 'job-brief' });
    const pause = button('Pause', () => group.pause()), play = button('Go on', () => group.resume()), again = button('Try again', () => group.resume());
    const stop = button('Stop', async () => {
        if (await confirmBox({ title: 'Stop uploading?', action: 'Stop', danger: true,
            text: (group.all.length > 1 ? 'Files that are complete stay on the drive. ' : '') + 'What has arrived of ' + (group.all.length > 1 ? 'the others' : group.title) + ' is deleted.' })) group.stop();
    });
    const close = closeButton('Take it off the list', () => remove(group));
    const items = Array.from({ length: TOGETHER }, () => h('p', { class: 'job-item' })); // the files that are on their way
    const problems = h('details', { hidden: true }, h('summary', null, 'What did not work'), h('ul'));
    let shown = '';
    return {
        el: h('div', { class: 'job' }, h('header', null, h('div', null, title, where), brief, again, pause, play, stop, close), bar, text, items, problems),
        update() {
            const now = group.count(), one = group.all.length === 1 && group.all[0], { current } = now;
            const waits = !now.over && (!current || current.state === 'lost' || current.state === 'away');
            setText(title, (now.over ? '' : 'Uploading ') + group.title);
            title.title = group.title;
            setText(where, place(group.port, group.folder));
            this.el.classList.toggle('bad', now.over && now.failed.length > 0);
            this.el.classList.toggle('good', now.over && !now.failed.length);
            show(bar, !now.over);
            show(again, now.over && now.failed.length > 0);
            show(pause, !!current && (current.state !== 'checking' || now.waiting > 0)); // the host ends the check alone
            show(play, !now.over && !current && now.paused > 0);
            show(stop, !now.over);
            show(close, now.over);
            const part = one ? (one.size ? one.done / one.size : 0) : now.size ? now.written / now.size : now.done / group.all.length;
            if (current && current.state === 'connecting' && !part) bar.removeAttribute('value'); else bar.value = part;
            setText(brief, now.over ? (now.failed.length ? 'Failed' : 'Done') : !now.current ? (now.paused ? 'Paused' : '') : waits ? 'Waits' : Math.floor(part * 100) + ' %');
            setText(text, now.over ? resultText(group, now) : groupText(group, now));
            items.forEach((item, i) => {
                const u = one || waits ? null : now.running[i];
                setText(item, u ? u.name + (u.state === 'checking' ? ' · ' + lower(uploadText(u)) : '') : '');
            });
            const key = one ? '' : JSON.stringify(now.failed.map(u => [u.name, u.error]));
            if (key === shown) return;
            shown = key;
            show(problems, !one && now.failed.length > 0);
            problems.lastElementChild.replaceChildren(...now.failed.map(u => h('li', null, u.name + ': ' + u.error)));
        }
    };
}

// One that waits for its file, or belongs to another window
function newBegunCard(port, id, look, hide) {
    let begun = null;
    const title = h('b'), where = h('small'), bar = h('progress', { max: 1 }), text = h('p');
    const choose = button('Choose the file', () => goOn(port, begun));
    const end = button('Delete', async () => {
        if (!await confirmBox({ title: 'Delete the unfinished upload?', action: 'Delete', danger: true, text: 'What has arrived of ' + begun.name + ' is deleted.' })) return;
        try { await api('DELETE', '/api/v1/storage/' + port + '/uploads/' + id); } catch (err) { if (err.status !== 404) toastError(err); }
        look();
    });
    return {
        el: h('div', { class: 'job' }, h('header', null, h('div', null, title, where), choose, end, closeButton('Not now', hide)), bar, text),
        update(now) {
            begun = now;
            const part = now.size ? now.have / now.size : 0;
            setText(title, now.name);
            setText(where, place(port, now.folder));
            bar.value = part;
            show(choose, !now.active);
            show(end, !now.active);
            setText(text, now.active ? 'Is being uploaded in another window'
                : Math.floor(part * 100) + '% of ' + formatBytes(now.size) + ' is on the USB drive. Choose the same file again to go on. It is kept until ' + day(now.until) + '.');
        }
    };
}

// The cards of one port, also with what waits on its drive, or those of all
// ports. Call draw() after a change of the port. wanted says which groups are
// shown, and whether those that wait are.
export function newFileUploadList(port = '', wanted = { group: () => true, begun: () => true }) {
    const el = h('div', { class: 'jobs', hidden: true }), cards = new Map();
    const later = new Set(); // not now
    let begun = [], driveIs = '', timer = 0;

    async function look() {
        clearTimeout(timer);
        const drive = driveIs;
        const list = drive ? await unfinished(port).catch(() => []) : [];
        if (drive !== driveIs) return;
        begun = list;
        draw();
        if (begun.some(b => b.active && !mine(b)) && el.isConnected) timer = setTimeout(look, LOOK_AGAIN_MS);
    }
    const mine = b => groups.some(g => g.all.some(u => u.id === b.id && u.state !== 'done'));

    function draw() {
        if (port) {
            const unit = ports.find(port);
            const now = unit && account.may('files', port) && withKVM(unit) && unit.storage_browsable ? unit.storage_uuid + unit.storage_device + ' here' : '';
            if (now !== driveIs) { driveIs = now; begun = []; look(); }
        }
        const now = [...groups.filter(g => g.all.length && (port ? g.port === port : account.may('files', g.port)) && wanted.group(g)).map(g => [g, g, () => newGroupCard(g)]),
            ...begun.filter(b => !mine(b) && !later.has(b.id) && wanted.begun()).map(b => [b.id, b, () => newBegunCard(port, b.id, look, () => { later.add(b.id); draw(); })])];
        for (const [key, card] of cards) if (!now.some(n => n[0] === key)) { card.el.remove(); cards.delete(key); }
        now.forEach(([key, value, build], index) => {
            if (!cards.has(key)) cards.set(key, build());
            const card = cards.get(key);
            card.update(value);
            if (el.children[index] !== card.el) el.insertBefore(card.el, el.children[index] || null);
        });
        show(el, now.length > 0);
    }
    const unfollow = [];
    const follow = (set, fn) => { set.add(fn); unfollow.push(() => set.delete(fn)); };
    follow(listeners, draw);
    follow(arrivedListeners, uuid => { if (uuid === port) look(); });
    return { el, draw, fresh: () => { later.clear(); look(); }, close: () => { clearTimeout(timer); unfollow.forEach(fn => fn()); } };
}

// Called with the port when a file is complete or deleted
export function onFileArrived(fn) { arrivedListeners.add(fn); return () => arrivedListeners.delete(fn); }
