/*
    uploads.js — sends files to the host: images into the library or straight
    to the USB drive of a port, and files into a folder of a drive

    A file goes over a websocket in chunks of 1 MB with a hash each, so it
    gets through proxies that limit the size of a request. The host confirms
    what is on its disk. When the connection breaks, the upload goes on from
    there. At the end the host reads the whole file again and checks it. The
    messages are explained in mod/upload/upload.go.

    Uploads go on while other pages of this window are open. Those that go into
    a folder of a drive belong to a group, see file-uploads.js.
*/
import { api, randomID, toast, formatBytes, formatSpeed } from './util.js';
import { live } from './live.js';
import { ports } from './ports.js';
import { sha256, hex } from './sha256.js';

const AHEAD = 16;            // chunks that are sent but not confirmed yet
const HEADER = 4 + 32;       // number and hash in front of a chunk
const FIRST_RETRY_MS = 1000;
const LAST_RETRY_MS = 15000;
const SILENCE_MS = 90000;    // the connection is dead
const SPEED_MS = 10000;      // the speed is the average of this time
const CLOSE_LOGGED_OUT = 4003;
const SMALL = 8 << 20;       // files up to this size go to a drive together
export const TOGETHER = 4;

let list = [];
const listeners = new Set();
let drawing = 0;
function changed() { // at most ten times per second
    if (!drawing) drawing = setTimeout(() => { drawing = 0; listeners.forEach(fn => fn()); }, 100);
}

const same = (a, b) => a.length === b.length && a.every((v, i) => v === b[i]);
const decode = text => Uint8Array.from(atob(text || ''), c => c.charCodeAt(0));

// Tells how fast something grows
export class Meter {
    marks = []; // [time, bytes]
    add(bytes) {
        const now = performance.now();
        this.marks.push([now, bytes]);
        while (this.marks.length > 2 && now - this.marks[0][0] > SPEED_MS) this.marks.shift();
    }
    // bytes per second, 0 if it is not known yet
    get speed() {
        const first = this.marks[0], last = this.marks[this.marks.length - 1];
        return first && last[0] - first[0] > 1500 ? (last[1] - first[1]) / (last[0] - first[0]) * 1000 : 0;
    }
}

const PATHS = {
    library: () => '/api/v1/iso/upload',
    image: port => '/api/v1/storage/' + port + '/isowrite/upload',
    files: port => '/api/v1/storage/' + port + '/upload'
};

class Upload {
    // options: to ('library', 'image' for the whole drive of a port or 'files'
    // for a folder of it), port, folder, replace, and id for one that was
    // started before
    constructor(file, { to = 'library', port = '', folder = '', replace = false, id = '' }) {
        Object.assign(this, { file, to, port, folder, replace, name: file.name, size: file.size, id: id || randomID() });
        this.started = !!id;   // the host knows it
        // waiting, connecting, comparing, sending, checking, paused, lost,
        // away (the KVM does not have the drive), done or failed
        this.state = 'waiting';
        this.done = 0;         // bytes of the current step
        this.chunk = 1 << 20;
        this.hashes = [];      // of the chunks of the file, as far as they are known
        this.confirmed = 0;    // chunks
        this.error = '';
        this.retryMs = FIRST_RETRY_MS;
        this.run = 0;          // changes when the work of a connection is void
        this.meter = new Meter();
    }

    get running() { return !['waiting', 'paused', 'done', 'failed'].includes(this.state); }
    get over() { return this.state === 'done' || this.state === 'failed'; }

    set(state, error = '') {
        if (state !== this.state) this.meter = new Meter();
        [this.state, this.error] = [state, error];
        changed();
    }

    progress(bytes) {
        this.done = Math.min(bytes, this.size);
        this.meter.add(this.done);
        changed();
    }
    get speed() { return this.meter.speed; }

    connect() {
        const run = ++this.run;
        clearTimeout(this.retry);
        this.set('connecting');
        const socket = this.socket = new WebSocket((window.location.protocol === 'https:' ? 'wss://' : 'ws://') + window.location.host +
            PATHS[this.to](this.port));
        const heard = () => {
            clearTimeout(this.silence);
            this.silence = setTimeout(() => this.lost(run), SILENCE_MS);
        };
        heard();
        socket.binaryType = 'arraybuffer';
        socket.addEventListener('open', () => socket.send(JSON.stringify({
            type: 'start', id: this.id, name: this.name, folder: this.folder, size: this.size, replace: this.replace, again: this.started
        })));
        socket.addEventListener('message', event => {
            if (run !== this.run) return;
            heard();
            const message = JSON.parse(event.data);
            switch (message.type) {
            case 'state':
                this.started = true;
                this.send(run, message).catch(err => {
                    if (run !== this.run) return;
                    this.stop();
                    console.error('Upload:', err);
                    this.set('failed', 'The file cannot be read any more. It may have been moved or changed.');
                    next();
                });
                break;
            case 'writing':
                if (this.state === 'sending') this.progress(message.done);
                break;
            case 'written':
                this.retryMs = FIRST_RETRY_MS;
                this.confirmed = message.have;
                if (this.state === 'sending') this.progress(this.confirmed * this.chunk);
                if (this.room) this.room();
                break;
            case 'checking':
                if (this.state !== 'checking') this.set('checking');
                this.progress(message.done);
                break;
            case 'done':
                this.stop();
                this.name = message.name || this.name;
                this.set('done');
                if (this.to === 'library') toast(this.name + ' is in the library, complete and checked', 'success', 6000);
                forget(this);
                break;
            case 'error':
                if (message.code === 'again') { this.lost(run); break; }
                this.stop();
                if (message.code === 'away') { this.set('away'); this.retry = setTimeout(() => this.connect(), LAST_RETRY_MS); break; }
                if (message.code === 'moved') this.set('paused', 'It goes on in another window.');
                else this.set('failed', message.message);
                if (message.code === 'gone') [this.started, this.done] = [false, 0];
                // A drive that was being written has a job that tells more
                if (this.to === 'image') { if (!this.started) toast(message.message, 'error'); forget(this); }
                next();
            }
        });
        socket.addEventListener('close', event => {
            if (run !== this.run) return;
            if (event.code === CLOSE_LOGGED_OUT) { window.location.href = '/login.html'; return; }
            this.lost(run);
        });
    }

    // Sends what the host does not have yet
    async send(run, { have, hashes, chunk }) {
        const { file, size } = this, count = Math.ceil(size / chunk), theirs = decode(hashes);
        this.chunk = chunk;
        const read = async n => {
            const data = new Uint8Array(HEADER + Math.min(chunk, size - n * chunk));
            data.set(new Uint8Array(await file.slice(n * chunk, (n + 1) * chunk).arrayBuffer()), HEADER);
            this.hashes[n] = await sha256(data.subarray(HEADER));
            return data;
        };
        let first = have;
        if (theirs.length) {
            // Is it really the same file? After a reload it was chosen again.
            for (first = 0; first < have; first++) {
                if (!this.hashes[first]) {
                    if (this.state !== 'comparing') this.set('comparing');
                    await read(first);
                    if (run !== this.run) return;
                    this.progress((first + 1) * chunk);
                }
                if (!same(this.hashes[first], theirs.subarray(first * 32, first * 32 + 32))) break;
            }
        }
        this.confirmed = first;
        this.set('sending');
        this.progress(first * chunk);
        this.socket.send(JSON.stringify({ type: 'begin', from: first }));
        for (let n = first; n < count; n++) {
            while (n - this.confirmed >= AHEAD) {
                await new Promise(resolve => { this.room = resolve; });
                if (run !== this.run) return;
            }
            const data = await read(n);
            if (run !== this.run || this.socket.readyState !== WebSocket.OPEN) return;
            new DataView(data.buffer).setUint32(0, n);
            data.set(this.hashes[n], 4);
            this.socket.send(data);
        }
        const all = new Uint8Array(count * 32);
        for (let n = 0; n < count; n++) if (this.hashes[n]) all.set(this.hashes[n], n * 32);
        const hash = hex(await sha256(all));
        if (run === this.run && this.socket.readyState === WebSocket.OPEN) this.socket.send(JSON.stringify({ type: 'finish', hash }));
    }

    // Ends the connection and everything that belongs to it
    // code 4000 tells the host that this page will be back
    stop(code = 1000) {
        this.run++;
        clearTimeout(this.retry);
        clearTimeout(this.silence);
        if (this.room) this.room();
        if (this.socket) this.socket.close(code);
        this.socket = null;
    }

    lost(run) {
        if (run !== this.run) return;
        this.stop(4000);
        this.set('lost');
        this.retry = setTimeout(() => this.connect(), this.retryMs);
        this.retryMs = Math.min(this.retryMs * 2, LAST_RETRY_MS);
    }

    pause() {
        this.stop();
        this.set('paused');
        next();
    }

    // Also after it failed. Waits for others that go to the library.
    resume() {
        this.retryMs = FIRST_RETRY_MS;
        this.set('waiting');
        next();
    }

    async cancel() {
        this.stop();
        forget(this);
        if (this.started && this.to !== 'image') {
            await api('DELETE', PATHS[this.to](this.port) + 's/' + this.id).catch(err => { if (err.status !== 404) throw err; });
        }
    }
}

function forget(upload) {
    list = list.filter(u => u !== upload);
    changed();
    next();
}

// One after the other to the same disk, it is not faster with two. With small
// files most of the time goes into waiting, so a few of them go together.
function next() {
    const running = new Map(); // by disk
    const disk = u => u.to + u.port;
    for (const u of list) if (u.running) running.set(disk(u), [...running.get(disk(u)) || [], u]);
    for (const upload of [...list]) {
        if (upload.state !== 'waiting') continue;
        const others = running.get(disk(upload)) || [];
        const small = upload.to === 'files' && others.length < TOGETHER &&
            [upload, ...others].every(u => u.size <= SMALL && u.state !== 'lost' && u.state !== 'away');
        if (others.length && !small && upload.to !== 'image') continue;
        running.set(disk(upload), [...others, upload]);
        upload.connect();
    }
}

export const uploads = {
    get all() { return list; },
    get active() { return list.some(u => u.running || u.state === 'waiting'); },
    onChange(fn) { listeners.add(fn); return () => listeners.delete(fn); },
    find: id => list.find(u => u.id === id),
    // Takes one that is not running off the list, what has arrived stays
    drop: forget,
    add(file, options = {}) {
        const upload = new Upload(file, options);
        list = [...list, upload];
        changed();
        next();
        return upload;
    }
};

ports.onChange(() => list.forEach(u => {
    if (u.state === 'away' && (ports.find(u.port) || {}).storage_browsable) u.connect();
}));
const retryNow = () => list.forEach(u => { if (u.state === 'lost') { u.retryMs = FIRST_RETRY_MS; u.connect(); } });
live.on('online', on => { if (on) retryNow(); });
window.addEventListener('online', retryNow);

export function timeLeft(seconds) {
    if (!(seconds >= 0) || seconds === Infinity) return '';
    if (seconds < 60) return 'less than a minute left';
    if (seconds < 5400) return 'about ' + Math.round(seconds / 60) + ' min left';
    return 'about ' + Math.round(seconds / 3600) + ' h left';
}

// What an upload is doing, in a few words
export function uploadText(u) {
    const percent = Math.floor(u.size ? u.done / u.size * 100 : 100) + '%', ofSize = percent + ' of ' + formatBytes(u.size);
    const speed = u.speed ? [formatSpeed(u.speed), timeLeft((u.size - u.done) / u.speed)] : [];
    const text = {
        waiting: ['Waits until the others are done'],
        connecting: ['Connecting…'],
        comparing: ['Comparing the file with what is there already', percent],
        sending: ['Uploading', ofSize + ' is on the ' + (u.to === 'files' ? 'USB drive' : 'disk of the host'), ...speed],
        checking: ['Checking the stored file', percent, ...speed],
        paused: ['Paused', u.error || (u.done ? ofSize : '')],
        lost: ['The connection is lost, it goes on by itself'],
        away: ['Goes on when the KVM has the USB drive again'],
        failed: ['Failed: ' + u.error]
    }[u.state] || [];
    return text.filter(Boolean).join(' · ');
}
