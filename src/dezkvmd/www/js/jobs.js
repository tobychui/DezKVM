/*
    jobs.js — what takes long: copying files between ports and writing images

    A job runs on the host and goes on when the page is closed. The page only
    follows it. The fields are those of View in mod/jobs/jobs.go.
*/
import { h, api, setText, show, toast, toastError, confirmBox, formatBytes, formatSpeed } from './util.js';
import { icon } from './icons.js';
import { live } from './live.js';
import { ports, account } from './ports.js';
import { timeLeft } from './uploads.js';

let list = []; // the newest first
const listeners = new Set(), endListeners = new Set();

export const jobs = {
    inSight: '', // the port whose cards are in the corner of the viewer: no message says the same again
    running: uuid => list.find(job => !over(job) && job.ports.includes(uuid)),
    onChange(fn) { listeners.add(fn); return () => listeners.delete(fn); },
    // Called with every job that ends while the page is open
    onEnd(fn) { endListeners.add(fn); return () => endListeners.delete(fn); }
};

const over = job => job.state !== 'waiting' && job.state !== 'running';
export const jobOver = over;
const call = (fns, job) => [...fns].forEach(fn => {
    try { fn(job); } catch (e) { console.error('Jobs:', e); }
});

/* --------------------------------------------------------------- texts */

const BRIEFLY = { done: 'Done', cancelled: 'Stopped', failed: 'Failed' }; // for a card of one line
const DOING = { image: 'Writing', copy: 'Copying', move: 'Moving' };
const STEPS = {
    looking: 'Looking at the files…',
    arranging: 'Arranging the files of Windows Setup…',
    flushing: 'Writing the last data to the drive…',
    switching: 'Connecting the drive to the computer…',
    writing: 'Writing',
    checking: 'Checking'
};
const files = n => n + (n === 1 ? ' file' : ' files');
const portName = uuid => (ports.find(uuid) || {}).name || 'a port that is gone';

function placeText(job) {
    if (job.kind === 'image') return portName(job.ports[0]) + ' · USB drive';
    const [from, to] = job.ports;
    return from === to ? portName(from) : portName(from) + ' → ' + portName(to);
}

export function progressText(job) {
    if (job.state === 'waiting') return 'Waits until the drive is free';
    const parts = [STEPS[job.step] || 'Starting…'];
    if (job.step === 'writing' || job.step === 'checking') {
        if (job.percent >= 0) parts.push(Math.floor(job.percent) + '% of ' + formatBytes(job.total_b));
        else parts.push(formatBytes(job.written_b));
        if (job.speed_bps) parts.push(formatSpeed(job.speed_bps));
        if (job.seconds_left >= 0) parts.push(timeLeft(job.seconds_left));
    }
    return parts.filter(Boolean).join(' · ');
}

const sentence = text => text ? text[0].toUpperCase() + text.slice(1) + (/[.!?]$/.test(text) ? '' : '.') : '';

function resultText(job) {
    const parts = [];
    if (job.kind === 'image') {
        if (job.state === 'done') return ['Written and checked', 'Connect the drive to the computer and restart it to start from the image', job.message].map(sentence).join(' ').trim();
        if (job.state === 'cancelled') parts.push(job.message || 'Cancelled', 'The drive holds only a part of the image');
        else parts.push('Failed: ' + job.message);
        return parts.map(sentence).join(' ');
    }
    if (job.state === 'cancelled') parts.push(job.message || 'Cancelled');
    if (job.state === 'failed') parts.push(job.problems ? job.message : 'Failed: ' + job.message);
    if (!job.problems && (job.files_done || job.state === 'done')) {
        parts.push(files(job.files_done || 0) + (job.kind === 'move' ? ' moved' : ' copied') + (job.state === 'done' ? ' and checked' : ''));
    }
    if (job.skipped) parts.push(files(job.skipped) + ' existed already');
    if (job.state === 'done') parts.push(job.message);
    else if (job.files_done) parts.push('To do the rest, copy again and skip what exists');
    return parts.filter(Boolean).map(sentence).join(' ');
}

/* --------------------------------------------------------------- cards */

async function end(job) {
    if (!over(job)) {
        const image = job.kind === 'image';
        if (!await confirmBox({
            title: image ? 'Stop writing the image?' : 'Stop copying?', action: 'Stop', danger: true,
            text: image ? 'The drive cannot be used until something else is written to it or it is formatted.'
                : 'Files that are complete stay on the drive.'
        })) return;
    }
    api('DELETE', '/api/v1/jobs/' + job.id).catch(err => { if (err.status !== 404) toastError(err); });
}

function newCard(first) {
    let job = first;
    const title = h('b'), place = h('small'), bar = h('progress', { max: 100 });
    const text = h('p', { role: 'status' }), item = h('p', { class: 'job-item' }), brief = h('span', { class: 'job-brief' });
    const stop = h('button', { class: 'job-end', onclick: () => end(job) });
    const problems = h('details', { hidden: true }, h('summary', null, 'What did not work'), h('ul'));
    let shown = '';
    const el = h('div', { class: 'job' }, h('header', null, h('div', null, title, place), brief, stop), bar, text, item, problems);
    return {
        el,
        update(now) {
            job = now;
            const ended = over(job);
            setText(title, (ended ? '' : DOING[job.kind] + ' ') + job.title);
            title.title = job.title;
            setText(place, placeText(job));
            el.classList.toggle('bad', job.state === 'failed');
            el.classList.toggle('good', job.state === 'done');
            show(bar, !ended);
            show(stop, job.ports.every(p => account.may(job.kind === 'image' ? 'power' : 'files', p)));
            if (job.percent >= 0 && (job.step === 'writing' || job.step === 'checking')) bar.value = job.percent;
            else bar.removeAttribute('value');
            setText(brief, ended ? BRIEFLY[job.state] : bar.hasAttribute('value') ? Math.floor(job.percent) + ' %' : '');
            setText(text, ended ? resultText(job) : progressText(job));
            setText(item, job.item && job.item !== job.title ? job.item : '');
            if (stop.dataset.ended !== String(ended)) {
                stop.dataset.ended = String(ended);
                stop.replaceChildren(ended ? icon('close', 14) : 'Stop');
                stop.title = ended ? 'Take it off the list' : '';
                if (ended) stop.setAttribute('aria-label', stop.title);
            }
            const key = JSON.stringify(job.problems || []);
            if (key === shown) return;
            shown = key;
            show(problems, !!job.problems);
            problems.lastElementChild.replaceChildren(...(job.problems || []).map(p => h('li', null, p.name + ': ' + p.reason)));
        }
    };
}

// A list of the jobs that wanted() accepts: all that are not over, and the
// last few that are. Call draw() after a change.
export function newJobList(wanted, finishedShown) {
    const el = h('div', { class: 'jobs', hidden: true });
    const cards = new Map();
    return {
        el,
        draw() {
            let finished = 0;
            const now = list.filter(job => wanted(job) && (!over(job) || ++finished <= finishedShown));
            for (const [id, card] of cards) {
                if (!now.some(job => job.id === id)) { card.el.remove(); cards.delete(id); }
            }
            now.forEach((job, index) => {
                if (!cards.has(job.id)) cards.set(job.id, newCard(job));
                const card = cards.get(job.id);
                card.update(job);
                if (el.children[index] !== card.el) el.insertBefore(card.el, el.children[index] || null);
            });
            show(el, now.length > 0);
        }
    };
}

/* -------------------------------------------------------------- events */

function announce(job) {
    if (job.user !== account.name || job.state === 'cancelled' || job.ports.includes(jobs.inSight)) return;
    const what = { image: 'The image ' + job.title + ' is written', copy: job.title + ' is copied', move: job.title + ' is moved' }[job.kind];
    if (job.state === 'done') toast(what, 'success', 6000);
    else toast(DOING[job.kind] + ' ' + job.title + ' did not work: ' + job.message, 'error', 10000);
}

live.on('hello', data => {
    const before = list;
    list = data.jobs || [];
    call(listeners);
    // Some may have ended while the connection was lost
    for (const job of list) {
        if (over(job) && before.some(b => b.id === job.id && !over(b))) { announce(job); call(endListeners, job); }
    }
});
live.on('job', job => {
    const index = list.findIndex(j => j.id === job.id);
    const ended = over(job) && (index < 0 || !over(list[index]));
    if (index >= 0) list[index] = job; else list.unshift(job);
    call(listeners, job);
    if (ended) { announce(job); call(endListeners, job); }
});
live.on('job_removed', gone => {
    list = list.filter(job => job.id !== gone.id);
    call(listeners, gone);
});
