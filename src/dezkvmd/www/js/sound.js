/*
    sound.js — the sound of the remote computer

    It comes over one of two ways, the host has only one sound capture:
    - with the WebRTC stream as Opus, unless "outside WebRTC" is set or the
      host cannot do it
    - as plain samples over the websocket /api/v1/stream/{uuid}/audio

    Both go through a gain, so the volume can go up to 200 %. Browsers only
    start playing after a click or a key, see resume().
*/
import { store, clamp } from './util.js';

const RATES = { low: 16000, standard: 24000, high: 48000 }; // as in mod/usbcapture
const MAX_AHEAD_S = 0.2;
const RETRY_MS = 3000;

/* Settings of this browser */
export const soundSettings = {
    get quality() { return store.get('audioQuality', 'standard'); },
    set quality(q) { store.set('audioQuality', q); },
    get outsideWebRTC() { return store.flag('audioForceWebSocket', false); },
    set outsideWebRTC(on) { store.set('audioForceWebSocket', on); },
    get volume() { const v = parseInt(store.get('audioGain', '100'), 10); return isNaN(v) ? 100 : clamp(v, 0, 200); },
    set volume(v) { store.set('audioGain', clamp(Math.round(v), 0, 200)); },
    get muted() { return store.flag('dezkvm.muted', false); },
    set muted(on) { store.set('dezkvm.muted', on); },
    get on() { return this.quality !== 'disabled'; }
};

function newContext(options) {
    const Context = window.AudioContext || window.webkitAudioContext;
    return new Context({ latencyHint: 'interactive', ...options });
}

export class Sound {
    constructor(uuid, client) {
        this.uuid = uuid;
        this.client = client;
        this.wanted = false; // over the websocket
    }

    /* ---- volume ---- */

    get level() { return soundSettings.muted ? 0 : soundSettings.volume / 100; }

    applyVolume() {
        if (this.gain) this.gain.gain.setTargetAtTime(this.level, this.context.currentTime, 0.02);
        else if (this.element) this.element.volume = Math.min(1, this.level);
    }

    startContext(options) {
        this.context = newContext(options);
        this.gain = this.context.createGain();
        this.gain.gain.value = this.level;
        this.gain.connect(this.context.destination);
    }

    // True while the browser waits for a click before it plays
    get blocked() {
        return !!((this.context && this.context.state === 'suspended') || (this.element && this.element.paused));
    }

    resume() {
        if (this.element && this.element.paused) this.element.play().catch(() => {});
        if (this.context && this.context.state === 'suspended') this.context.resume().catch(() => {});
    }

    /* ---- from the WebRTC stream ---- */

    playStream(stream) {
        this.stop();
        // Chrome only feeds a WebRTC stream into Web Audio while a media
        // element plays it as well, so there is a silent one
        this.element = new Audio();
        this.element.muted = true;
        this.element.autoplay = true;
        this.element.srcObject = stream;
        try {
            this.startContext();
            this.context.createMediaStreamSource(stream).connect(this.gain);
        } catch (e) {
            console.warn('Sound without Web Audio, at most 100 %:', e);
            this.context = this.gain = null;
            this.element.muted = false;
            this.element.volume = Math.min(1, this.level);
        }
        this.resume();
    }

    /* ---- over the websocket ---- */

    startSocket() {
        this.stop();
        if (!soundSettings.on) return;
        this.wanted = true;
        this.connect();
    }

    connect() {
        const quality = soundSettings.quality;
        const rate = RATES[quality] || RATES.standard;
        const scheme = window.location.protocol === 'https:' ? 'wss://' : 'ws://';
        const socket = new WebSocket(scheme + window.location.host + '/api/v1/stream/' + this.uuid +
            '/audio?quality=' + encodeURIComponent(quality) + '&client=' + this.client);
        socket.binaryType = 'arraybuffer';
        this.socket = socket;
        socket.addEventListener('open', () => {
            if (this.socket !== socket) return;
            if (!this.context) this.startContext({ sampleRate: rate });
            this.playAt = 0;
            this.resume();
        });
        socket.addEventListener('message', event => {
            if (this.socket !== socket || typeof event.data === 'string') return;
            this.play(new Int16Array(event.data, 0, event.data.byteLength >> 1), rate);
        });
        socket.addEventListener('close', () => {
            if (this.socket !== socket) return;
            this.socket = null;
            if (this.wanted) this.retry = setTimeout(() => this.connect(), RETRY_MS);
        });
    }

    // Plays samples (left and right in turn) right after the ones before
    play(samples, rate) {
        const frames = samples.length >> 1;
        if (!this.context || !frames || this.context.state !== 'running') return;
        const now = this.context.currentTime;
        this.playAt = Math.max(this.playAt, now);
        if (this.playAt - now > MAX_AHEAD_S) return; // too late already, catch up
        const buffer = this.context.createBuffer(2, frames, rate);
        for (let ch = 0; ch < 2; ch++) {
            const data = buffer.getChannelData(ch);
            for (let i = 0; i < frames; i++) data[i] = samples[i * 2 + ch] / 32768;
        }
        const source = this.context.createBufferSource();
        source.buffer = buffer;
        source.connect(this.gain);
        source.start(this.playAt);
        this.playAt += buffer.duration;
    }

    stop() {
        this.wanted = false;
        clearTimeout(this.retry);
        const { socket, element, context } = this;
        this.socket = this.element = this.context = this.gain = null;
        if (socket) {
            if (socket.readyState === WebSocket.OPEN) socket.send('exit');
            socket.close();
        }
        if (element) { element.pause(); element.srcObject = null; }
        if (context) context.close().catch(() => {});
    }
}
