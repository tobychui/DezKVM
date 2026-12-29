/*
    capture.js — screenshots and recordings of the remote picture
*/
import { h, api, toast, toastError, download, fileStamp, formatClock, formatBytes, setText } from './util.js';
import { icon } from './icons.js';
import { selectArea, grab } from './area.js';

const FPS = 25;
const BITS_PER_SECOND = 8000000;

const fileName = (viewer, ending) =>
    (viewer.session.port ? viewer.session.port.name : 'dezkvm').replace(/[^\w.-]+/g, '_') + '-' + fileStamp() + ending;

/* ---------------------------------------------------------- recording */

let running = null; // the recording in progress

function startRecording(viewer, area) {
    const video = viewer.session.video;
    if (typeof MediaRecorder === 'undefined') throw new Error('This browser cannot record.');
    const size = video.size;
    if (!size) throw new Error('There is no picture to record.');
    const from = area || { x: 0, y: 0, ...size };
    const canvas = h('canvas');
    canvas.width = from.width & ~1; // encoders want even numbers
    canvas.height = from.height & ~1;
    const ctx = canvas.getContext('2d');
    const draw = () => {
        const element = viewer.session && viewer.session.video.size && viewer.session.video.element;
        if (element) ctx.drawImage(element, from.x, from.y, from.width, from.height, 0, 0, canvas.width, canvas.height);
    };
    draw();
    const type = ['video/webm;codecs=vp9', 'video/webm;codecs=vp8', 'video/webm'].find(t => MediaRecorder.isTypeSupported(t));
    const recorder = new MediaRecorder(canvas.captureStream(FPS), { mimeType: type, videoBitsPerSecond: BITS_PER_SECOND });
    const chunks = [], name = fileName(viewer, '.webm');
    recorder.addEventListener('dataavailable', e => { if (e.data.size) chunks.push(e.data); });
    recorder.addEventListener('stop', () => {
        const blob = new Blob(chunks, { type: 'video/webm' });
        download(blob, name);
        toast('Recording saved, ' + formatBytes(blob.size));
    });
    recorder.start(1000);
    const timer = setInterval(draw, 1000 / FPS);
    let since = Date.now(), before = 0;
    running = {
        get paused() { return recorder.state === 'paused'; },
        get time() { return before + (this.paused ? 0 : Date.now() - since); },
        pause() {
            if (this.paused) { recorder.resume(); since = Date.now(); }
            else { before = this.time; recorder.pause(); }
        },
        stop() {
            clearInterval(timer);
            running = null;
            recorder.stop();
        }
    };
}

export const recording = {
    get time() { return running && formatClock(running.time); },
    stop() { if (running) running.stop(); }
};

/* ------------------------------------------- the box in the toolbar */

export function captureBox(viewer, popover) {
    const preview = h('img', { class: 'v-preview', alt: 'Screenshot', hidden: true });
    let shot = null, url = '';

    // From the host, so it is exactly what the capture card delivers
    async function take() {
        try {
            const resp = await fetch('/api/v1/screenshot/' + viewer.session.uuid + '?t=' + Date.now(), { cache: 'no-store' });
            if (!resp.ok) throw new Error((await resp.text()).trim() || 'No picture');
            shot = await resp.blob();
            URL.revokeObjectURL(url);
            url = preview.src = URL.createObjectURL(shot);
            preview.hidden = false;
        } catch (err) { toastError(err); }
    }
    async function copy() {
        try {
            const bitmap = await createImageBitmap(shot);
            const canvas = h('canvas');
            canvas.width = bitmap.width;
            canvas.height = bitmap.height;
            canvas.getContext('2d').drawImage(bitmap, 0, 0);
            const png = await new Promise(resolve => canvas.toBlob(resolve, 'image/png'));
            await navigator.clipboard.write([new ClipboardItem({ 'image/png': png })]);
            toast('Picture copied');
        } catch { toast('The browser does not allow copying pictures here.', 'error'); }
    }
    const save = () => { if (shot) download(shot, fileName(viewer, shot.type === 'image/png' ? '.png' : '.jpg')); };

    async function start(whole) {
        try {
            const area = whole ? null : await popover.hideWhile(() => selectArea(viewer.session.video, 'Mark the area to record.'));
            if (!whole && !area) return;
            startRecording(viewer, area);
            update();
            viewer.update();
            popover.close();
        } catch (err) { toastError(err); }
    }
    const time = h('b', { class: 'v-time' });
    const pause = h('button', { class: 'v-btn', onclick: () => { running.pause(); update(); } });
    const idle = h('div', { class: 'v-buttons' },
        h('button', { class: 'v-btn', onclick: () => start(true) }, 'Whole screen'),
        h('button', { class: 'v-btn', onclick: () => start(false) }, 'An area'));
    const busy = h('div', { class: 'v-buttons' }, time, pause,
        h('button', { class: 'v-btn danger', onclick: () => { recording.stop(); update(); viewer.update(); } }, 'Stop and save'));
    function update() {
        idle.hidden = !!running;
        busy.hidden = !running;
        if (!running) return;
        setText(time, recording.time);
        setText(pause, running.paused ? 'Go on' : 'Pause');
    }
    update();
    popover.onOpen = () => { update(); take(); };
    popover.onTick = update;

    return h('div', { class: 'v-stack' },
        preview,
        h('div', { class: 'v-buttons' },
            h('button', { class: 'v-btn primary', onclick: save }, 'Save'),
            h('button', { class: 'v-btn', onclick: copy }, 'Copy'),
            h('button', { class: 'v-btn', onclick: take }, icon('refresh', 14), 'New')),
        h('h4', null, 'Record a video'), idle, busy);
}
