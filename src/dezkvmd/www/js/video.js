/*
    video.js — the picture of the remote computer

    MJPEG fills an <img>, WebRTC a <video>. The WebRTC connection also
    carries the sound (sound.js) unless that is off or not possible. When
    WebRTC fails, the picture comes as MJPEG and a notice says why. Pages that
    only watch get MJPEG without sound.
*/
import { h, api } from './util.js';
import { live } from './live.js';
import { host, ports, portWorks } from './ports.js';
import { soundSettings } from './sound.js';

const ICE_WAIT_MS = 2000;
const FIRST_PICTURE_MS = 10000;
const LOST_MS = 5000;
const RETRY_MS = 2000;
const MAX_FAILURES = 3;
const STALLED_MS = 8000;
// delay is the way to the host and back in ms. Only WebRTC knows the last
// three: how long pictures wait in the browser (ms), pictures it left out and
// packets that got lost.
const NO_STATS = { delay: null, bits: null, fps: null, buffer: null, dropped: null, lost: null };

// options: uuid, client, box (element for the picture), prefs, sound,
// isMain(), onNotice(text), onPicture()
export class Video {
    constructor(options) {
        Object.assign(this, options);
        this.running = false;
        this.mode = '';       // 'mjpeg' or 'webrtc'
        this.encoder = '';    // name of the video encoder of the host
        this.failures = 0;
        this.stats = NO_STATS;
        this.before = null;   // counters of the last measurement
    }

    /* The picture itself, null before the first one */
    get size() {
        const el = this.element;
        const width = el && (el.naturalWidth || el.videoWidth), height = el && (el.naturalHeight || el.videoHeight);
        return width && height ? { width, height } : null;
    }

    // Where the picture is on the page, without black bars
    pictureRect() {
        const size = this.size;
        if (!size) return null;
        const r = this.element.getBoundingClientRect();
        const scale = Math.min(r.width / size.width, r.height / size.height);
        const width = size.width * scale, height = size.height * scale;
        return { left: r.left + (r.width - width) / 2, top: r.top + (r.height - height) / 2, width, height, scale };
    }

    get wantsWebRTC() {
        return this.isMain() && this.prefs.streaming_mode === 'webrtc' && typeof RTCPeerConnection !== 'undefined';
    }

    start() {
        const webrtc = this.wantsWebRTC;
        this.stop(!webrtc); // a new WebRTC stream replaces the old one by itself
        this.running = true;
        this.failures = 0;
        if (webrtc) this.startWebRTC(); else this.startMJPEG();
    }

    // The page became the main one, or is not any more
    placeChanged() {
        if (this.mode === 'webrtc' || this.wantsWebRTC) this.start();
        else if (this.isMain()) this.sound.startSocket();
        else this.sound.stop();
    }

    // End of the session. tellHost is false when it moved to another page.
    stop(tellHost = true) {
        const wasWebRTC = this.mode === 'webrtc';
        this.running = false;
        this.clear();
        this.sound.stop();
        if (wasWebRTC && tellHost) {
            fetch('/api/v1/webrtc/' + this.uuid + '/stop?client=' + this.client, { method: 'POST', keepalive: true }).catch(() => {});
        }
    }

    clear() {
        clearTimeout(this.retry);
        clearTimeout(this.watch);
        this.mode = this.encoder = '';
        this.before = null;
        this.stats = NO_STATS;
        if (this.pc) { this.pc.close(); this.pc = null; }
        if (this.element) {
            if (this.element.tagName === 'IMG') this.element.removeAttribute('src'); // ends the request
            else this.element.srcObject = null;
            this.element.remove();
            this.element = null;
        }
    }

    // The picture was away: the port unit was unplugged or the host restarted
    restart() {
        if (this.running) this.start();
    }

    /* ---- MJPEG ---- */

    startMJPEG() {
        this.clear();
        this.mode = 'mjpeg';
        const img = h('img', { alt: '', draggable: 'false' });
        img.addEventListener('load', () => { if (this.element === img) this.onPicture(); });
        img.addEventListener('error', () => {
            if (this.element !== img) return;
            clearTimeout(this.retry);
            this.retry = setTimeout(() => { if (this.element === img) img.src = this.mjpegURL(); }, RETRY_MS);
        });
        this.element = img;
        this.box.append(img);
        img.src = this.mjpegURL();
        this.lastFrameAt = performance.now();
        if (this.isMain()) this.sound.startSocket();
    }

    mjpegURL() {
        return '/api/v1/stream/' + this.uuid + '/video?client=' + this.client + '&t=' + Date.now();
    }

    /* ---- WebRTC ---- */

    async startWebRTC() {
        this.clear();
        this.mode = 'webrtc';
        const video = h('video', { autoplay: true, muted: true, playsInline: true });
        video.addEventListener('resize', () => { if (this.element === video) this.onPicture(); });
        this.element = video;
        this.box.append(video);

        const withSound = soundSettings.on && !soundSettings.outsideWebRTC;
        this.sound.stop();
        const pc = new RTCPeerConnection({ iceServers: host.stun_server ? [{ urls: 'stun:' + host.stun_server }] : [] });
        this.pc = pc;
        const current = () => this.pc === pc && this.running;

        pc.addTransceiver('video', { direction: 'recvonly' });
        if (withSound) pc.addTransceiver('audio', { direction: 'recvonly' });
        pc.addEventListener('track', event => {
            if (!current()) return;
            const stream = event.streams[0] || new MediaStream([event.track]);
            if (event.track.kind === 'audio') { this.sound.playStream(stream); return; }
            video.srcObject = stream;
            video.play().catch(() => {});
        });
        pc.addEventListener('connectionstatechange', () => {
            if (!current()) return;
            clearTimeout(this.watch);
            if (pc.connectionState === 'connected') this.failures = 0;
            if (pc.connectionState === 'failed') this.webrtcFailed('the connection failed');
            if (pc.connectionState === 'disconnected') {
                this.watch = setTimeout(() => { if (current()) this.webrtcFailed('the connection was lost'); }, LOST_MS);
            }
        });

        let answer;
        try {
            await pc.setLocalDescription(await pc.createOffer());
            await gathered(pc);
            if (!current()) return;
            answer = await api('POST', '/api/v1/webrtc/' + this.uuid + '/offer', {
                sdp: pc.localDescription.sdp,
                encoder: this.prefs.video_encoder || 'auto',
                variant: this.prefs.video_encoder_variant || '',
                bitrate_kbps: this.prefs.video_bitrate_kbps || 0,
                client_id: this.client,
                audio: withSound,
                audio_quality: soundSettings.quality
            });
            if (!current()) return;
            await pc.setRemoteDescription({ type: 'answer', sdp: answer.sdp });
        } catch (err) {
            if (!current()) return;
            if (err.status === 409) { this.startMJPEG(); return; } // another page is the main one
            // Without the capture card or the host, trying again is all there is to do
            const away = err.status === 0 || !portWorks(ports.find(this.uuid), 'video');
            if (away) this.retry = setTimeout(() => { if (current()) this.startWebRTC(); }, RETRY_MS);
            else this.fallBack(err.message);
            return;
        }
        if (!current()) return;
        this.encoder = answer.encoder_name || '';
        if (withSound ? !answer.audio : soundSettings.on) this.sound.startSocket();
        this.watch = setTimeout(() => {
            if (current() && pc.connectionState !== 'connected') this.webrtcFailed('no connection to the host');
        }, FIRST_PICTURE_MS);
    }

    webrtcFailed(reason) {
        clearTimeout(this.watch);
        if (++this.failures >= MAX_FAILURES) this.fallBack(reason);
        else this.startWebRTC();
    }

    fallBack(reason) {
        this.onNotice('WebRTC does not work (' + reason.replace(/\.$/, '') + '), so the picture comes as MJPEG.');
        this.stop();
        this.running = true;
        this.startMJPEG();
    }

    /* ---- numbers ---- */

    // Called every second while the session runs. Fills this.stats.
    async measure() {
        const { pc, mode } = this;
        if (!this.running) return;
        const now = performance.now();
        let delay = null, bytes = null, frames = null, fps = null, buffer = null, dropped = null, lost = null;
        let waited = 0, shown = 0; // seconds and pictures so far
        if (mode === 'webrtc') {
            if (!pc) return;
            for (const s of (await pc.getStats()).values()) {
                if (s.type === 'inbound-rtp' && s.kind === 'video') {
                    bytes = s.bytesReceived;
                    frames = s.framesDecoded;
                    [dropped, lost] = [s.framesDropped ?? null, s.packetsLost ?? null];
                    [waited, shown] = [s.jitterBufferDelay || 0, s.jitterBufferEmittedCount || 0];
                }
                if (s.type === 'candidate-pair' && s.state === 'succeeded' && s.nominated && s.currentRoundTripTime !== undefined) {
                    delay = s.currentRoundTripTime * 1000;
                }
            }
        } else {
            const pong = await live.ping(this.uuid, this.client);
            if (pong) ({ ms: delay, bytes, frames } = pong);
        }
        if (this.mode !== mode || this.pc !== pc) return; // started again meanwhile
        const last = this.before;
        let bits = null;
        if (bytes !== null && last && last.bytes !== null && bytes >= last.bytes) {
            const seconds = (now - last.now) / 1000;
            bits = (bytes - last.bytes) * 8 / seconds;
            fps = (frames - last.frames) / seconds;
            if (shown > last.shown) buffer = (waited - last.waited) / (shown - last.shown) * 1000;
        }
        this.before = { now, bytes, frames, waited, shown };
        this.stats = { delay, bits, fps, buffer, dropped, lost };
        if (mode === 'mjpeg') this.checkMJPEG(now, fps);
    }

    // An MJPEG request that ended tells the page nothing, so look at the counter
    checkMJPEG(now, fps) {
        const port = ports.find(this.uuid);
        if (fps === null || fps > 0 || !portWorks(port, 'video')) { this.lastFrameAt = now; return; }
        if (now - this.lastFrameAt > STALLED_MS) {
            this.lastFrameAt = now;
            this.element.src = this.mjpegURL();
        }
    }
}

// Waits until the browser knows its addresses, but not for long
function gathered(pc) {
    if (pc.iceGatheringState === 'complete') return Promise.resolve();
    return new Promise(resolve => {
        const timer = setTimeout(resolve, ICE_WAIT_MS);
        pc.addEventListener('icegatheringstatechange', () => {
            if (pc.iceGatheringState === 'complete') { clearTimeout(timer); resolve(); }
        });
    });
}
