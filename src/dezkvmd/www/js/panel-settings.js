/*
    panel-settings.js — the settings of a port for picture and sound

    Most are stored on the host with the port. The volume and the fitting of the
    picture belong to this browser. Keyboard and mouse are in panel-input.js.
*/
import { h, api, setText, show, toast, toastError } from './util.js';
import { portWorks } from './ports.js';
import { soundSettings } from './sound.js';
import { pauseSettings } from './pause.js';
import { viewSettings } from './session.js';
import { SHARPNESS } from './sharpen.js';
import { resolutionsOf, resolutionName } from './resolutions.js';
import { toggle, segments, slider, heading, fixed } from './setting-rows.js';
import { cursorRow, driveRows } from './panel-input.js';

const BITRATES = { 2000: 'Low', 4000: 'Medium', 8000: 'High' }; // kbit/s

/* ---------------------------------------------------------------- video */

function videoRows(viewer, save) {
    const { uuid, prefs } = viewer.session;
    const webrtc = () => prefs.streaming_mode === 'webrtc';

    const mode = segments('Stream', { webrtc: 'WebRTC', mjpeg: 'MJPEG' }, () => prefs.streaming_mode || 'mjpeg',
        value => save({ streaming_mode: value }));
    const firefox = h('p', { class: 'v-note' }, 'Firefox often shows WebRTC with delay. MJPEG works better there.');

    // Quality of WebRTC. MJPEG comes from the capture card as it is.
    let custom = !(prefs.video_bitrate_kbps in BITRATES);
    const quality = segments('Quality', { ...BITRATES, custom: 'Custom' },
        () => (custom ? 'custom' : prefs.video_bitrate_kbps),
        value => {
            custom = value === 'custom';
            if (!custom) save({ video_bitrate_kbps: Number(value) }); else viewer.update();
        });
    const mbit = h('input', { type: 'number', min: 0.5, max: 50, step: 0.5, 'aria-label': 'Mbps', onchange: () => {
        const value = Number(mbit.value);
        if (value >= 0.5 && value <= 50) save({ video_bitrate_kbps: Math.round(value * 1000) });
        else mbit.value = prefs.video_bitrate_kbps / 1000;
    } });
    const customRow = h('label', { class: 'v-setting' }, 'Mbps', mbit);

    const resolution = h('select', { onchange: async () => {
        const [width, height, fps] = resolution.value.split('x');
        resolution.disabled = true;
        try {
            await api('POST', '/api/v1/resolution/change', new URLSearchParams({ uuid, width, height, fps }));
            if (viewer.session) viewer.session.video.restart();
        } catch (err) { toastError(err); }
        resolution.disabled = false;
        viewer.update();
    } });
    let loaded = false;
    async function loadResolutions() {
        if (loaded || !portWorks(viewer.session.port, 'video')) return;
        loaded = true;
        try {
            const list = await resolutionsOf(uuid);
            resolution.replaceChildren(...list.map(r => h('option', { value: r.join('x') }, resolutionName(r))));
            viewer.update();
        } catch { loaded = false; }
    }

    const encoder = h('select', { onchange: () => save({ video_encoder: encoder.value, video_encoder_variant: '' }) },
        h('option', { value: 'auto' }, 'Automatic'));
    const encoderNote = h('p', { class: 'v-note' });
    const encoderHints = h('div', { class: 'v-stack' });
    let encoders = null;
    async function loadEncoders() {
        if (encoders || !webrtc()) return;
        encoders = [];
        try {
            encoders = await api('GET', '/api/v1/webrtc/encoders') || [];
            encoder.append(...encoders.map(e => h('option', { value: e.backend + (e.variant ? ':' + e.variant : ''), disabled: !e.available },
                e.label + (e.available ? '' : ' (not available)'))));
            encoderHints.replaceChildren(...encoders.filter(e => !e.available && e.hint).map(e =>
                h('p', { class: 'v-note' }, h('b', null, e.label + ': '), e.detail + '. ' + e.hint)));
            viewer.update();
        } catch { encoders = null; }
    }
    const encoderRows = h('div', { class: 'v-stack' }, h('label', { class: 'v-setting' }, 'Encoder', encoder), encoderNote, encoderHints);

    const reconnect = h('button', { class: 'v-btn', onclick: async () => {
        reconnect.disabled = true;
        try {
            await api('POST', '/api/v1/reconnect/' + uuid);
            if (viewer.session) viewer.session.video.restart();
            toast('Video reconnected');
        } catch (err) { toastError(err); }
        reconnect.disabled = false;
    } }, 'Reconnect video');

    return [heading('Video'), mode, { el: firefox, update() { show(firefox, webrtc() && /firefox/i.test(navigator.userAgent)); } },
        quality, { el: customRow, update() {
            show(quality.el, webrtc());
            show(customRow, webrtc() && custom);
            if (document.activeElement !== mbit) mbit.value = (prefs.video_bitrate_kbps || 4000) / 1000;
        } },
        { el: h('label', { class: 'v-setting' }, 'Resolution', resolution), update() {
            loadResolutions();
            const port = viewer.session.port;
            if (port && !resolution.disabled && document.activeElement !== resolution) {
                resolution.value = [port.video_resolution_width, port.video_resolution_height, port.video_framerate].join('x');
            }
        } },
        { el: encoderRows, update() {
            show(encoderRows, webrtc());
            loadEncoders();
            encoder.value = prefs.video_encoder || 'auto';
            if (!encoder.value) encoder.value = 'auto';
            const chosen = (encoders || []).find(e => e.backend + (e.variant ? ':' + e.variant : '') === encoder.value);
            setText(encoderNote, chosen ? chosen.detail || '' : 'Uses the hardware when it can.');
        } },
        fitRow(viewer), sharpRow(viewer), countersRow(viewer),
        toggle('Copy read text at once', 'Text that is read from the screen, without showing it first', () => prefs.direct_ocr_to_clipboard, on => save({ direct_ocr_to_clipboard: on })),
        fixed(reconnect)];
}

/* Settings of this browser, for everybody */
const fitRow = viewer => toggle('Fit the picture to the window', '', () => viewSettings.fit, on => { viewSettings.fit = on; viewer.applyView(); });
const sharpRow = viewer => {
    const row = segments('Sharpen', SHARPNESS, () => viewSettings.sharpness, level => { viewSettings.sharpness = level; viewer.applyView(); viewer.update(); });
    return { el: h('div', null, row.el, h('p', { class: 'v-note' }, 'For small text and terminals. Photos and videos look harsh with it.')), update: row.update };
};
const countersRow = viewer => toggle('Show FPS and latency', 'Small counters in the corner of the screen', () => viewSettings.counters,
    on => { viewSettings.counters = on; viewer.updateCounters(); });

/* -------------------------------------------- window in the background */

function pauseRows(viewer) {
    const remind = toggle('Remind me before', 'A notification one minute before. The title of the tab counts down too.', () => pauseSettings.notify, async on => {
        const now = await pauseSettings.setNotify(on);
        if (on && !now) toast('This browser does not allow notifications here. Change that in its settings for this page.', 'warning', 8000);
        viewer.update();
    });
    return [heading('In the background'),
        toggle('Pause after 5 minutes', 'Leaves the port to others, and the host has less to do', () => pauseSettings.on, on => { pauseSettings.on = on; viewer.update(); }),
        { el: remind.el, update() { show(remind.el, pauseSettings.on); remind.update(); } }];
}

/* ---------------------------------------------------------------- sound */

function soundRows(viewer) {
    const { session } = viewer;
    const restart = () => {
        if (session.video.mode === 'webrtc') session.video.restart(); else session.sound.startSocket();
        viewer.update();
    };
    return [heading('Sound'),
        segments('Quality', { disabled: 'Off', low: 'Low', standard: 'Standard', high: 'High' }, () => soundSettings.quality,
            value => { soundSettings.quality = value; restart(); }),
        slider('Volume', 0, 200, 5, '%', () => soundSettings.volume, null,
            value => { soundSettings.volume = value; soundSettings.muted = false; session.sound.applyVolume(); viewer.update(); }),
        toggle('Send the sound outside WebRTC', 'Better quality, but it may not match the picture exactly', () => soundSettings.outsideWebRTC,
            on => { soundSettings.outsideWebRTC = on; restart(); })];
}

export const settingsPanel = {
    title: () => 'Settings',

    build(viewer) {
        const save = changes => viewer.session.save(changes).catch(err => { toastError(err); viewer.update(); });
        const el = h('div', { class: 'v-settings' });
        let rows = [], key = '';
        function update() {
            const { session, mayType } = viewer;
            if (el.hidden || !session) return;
            const now = session.mayInput + ' ' + mayType;
            if (key !== now) {
                key = now;
                rows = [...(session.mayInput ? videoRows(viewer, save) : [heading('Video'), fitRow(viewer), sharpRow(viewer)]), ...soundRows(viewer), ...pauseRows(viewer)];
                // Without the panel for keyboard and mouse
                if (!mayType) rows.push(heading('Mouse'), cursorRow(viewer), ...driveRows(viewer));
                if (!session.mayInput) rows.push(fixed(h('p', { class: 'v-note' }, 'The other settings belong to those who may use keyboard and mouse here.')));
                el.replaceChildren(...rows.map(row => row.el));
            }
            rows.forEach(row => row.update());
        }
        return { el, update, opened: update };
    }
};
