/*
    panel-port.js — the port panel: what is connected, live numbers, power,
    Wake-on-LAN
*/
import { h, api, setText, show, toast, toastError, copyText, formatBits } from './util.js';
import { icon } from './icons.js';
import { PORT_STATES, portWorks, isOff, driveText, DRIVE_WITH_COMPUTER, account, openPortSettings, continueAgents } from './ports.js';

const SURE_MS = 4000;

/* -------------------------------------------------- the five connections */

// The name of the switch in the settings, then what to show while it is on: the
// text is the tooltip, on tells whether the remote computer is connected
const CONNECTIONS = [
    ['Keys', 'keyboard', 'keyboard', p => (!portWorks(p, 'keyboard') ? [false, 'The keyboard chip of the port unit does not work']
        : p.keyboard_host === 'connected' ? [true, 'Keyboard and mouse are connected'] : [false, 'The remote computer does not see the keyboard'])],
    ['HDMI', 'screen', 'video', p => (!portWorks(p, 'video') ? [false, 'The capture card of the port unit does not work']
        : p.signal === 'ok' ? [true, 'The computer sends a picture'] : [false, 'No signal, or the screen is black'])],
    ['Sound', 'sound', 'sound', p => (portWorks(p, 'sound') ? [true, 'The sound of the HDMI cable is captured'] : [false, 'No sound capture'])],
    ['Drive', 'drive', 'drive', p => (!p.parts.drive ? [false, 'This port unit has no USB drive']
        : p.usb_mass_storage_side === DRIVE_WITH_COMPUTER ? [true, 'The remote computer has the USB drive'] : [false, 'The KVM has the USB drive'])],
    ['Power', 'power', 'power', p => (p.lights.power ? [true, 'The power light of the computer is on']
        : [false, 'The power light is off: the computer is off, or its cable is missing. Without a cable, switch it off in the settings of this port'])]
];

/* ---------------------------------------------------------------- texts */

function resolution(port, session) {
    const size = session.video && session.video.size;
    const width = size ? size.width : port.video_resolution_width, height = size ? size.height : port.video_resolution_height;
    if (!width || !portWorks(port, 'video')) return '–';
    return width + ' × ' + height + ' @ ' + port.video_framerate + ' Hz';
}

function stream(session) {
    const video = session.video;
    if (!video || session.moved || session.away) return '–';
    let text = 'MJPEG';
    if (video.mode === 'webrtc') text = 'WebRTC' + (video.encoder ? (/libx264|software/i.test(video.encoder) ? ', software' : ', hardware') : '');
    if (video.stats.fps !== null) text += ' · ' + Math.round(video.stats.fps) + ' fps';
    return text;
}

function control(port, session) {
    const { agent, script, person } = port.control || {};
    if (agent) return agent + (script ? ' (script)' : ' (agent)');
    if (session.moved) return 'You, elsewhere';
    if (!session.away && session.control && session.control.main && !session.control.watch) return 'You';
    return person || 'Nobody';
}

function hardware(port) {
    return [
        ['USB position', port.usb_path],
        ['Keyboard chip', port.usb_kvm_device],
        ['AUX chip', port.aux_mcu_device],
        ['Capture card', port.video_capture_dev],
        ['Video format', port.stream_info],
        ['Sound capture', port.audio_capture_dev],
        ['Sound format', port.audio_sample_rate ? port.audio_sample_rate + ' Hz, ' + port.audio_channels + ' channels' : ''],
        ['USB drive', port.storage_device],
        ['Drive ID', port.storage_uuid]
    ];
}

/* ---------------------------------------------------------------- parts */

function row(name, ...extra) {
    const value = h('dd');
    return { value, el: h('div', { class: 'v-fact' }, h('dt', null, name), ...extra, value) };
}

// A small line of the last values
function sparkline(values) {
    const known = values.filter(v => v !== null);
    const max = Math.max(10, ...known);
    const points = values.map((v, i) => (v === null ? null : (i * 72 / Math.max(1, values.length - 1)).toFixed(1) + ',' + (15 - v / max * 13).toFixed(1)));
    return points.filter(Boolean).join(' ');
}

// Power actions need a second click, one by accident could end someone's work
function powerButton(viewer, text, action, done) {
    let armed = 0;
    const button = h('button', { class: 'v-btn' }, text);
    const disarm = () => { clearTimeout(armed); armed = 0; button.classList.remove('danger'); button.textContent = text; };
    button.addEventListener('click', async () => {
        if (!armed) {
            button.classList.add('danger');
            button.textContent = 'Sure?';
            armed = setTimeout(disarm, SURE_MS);
            return;
        }
        disarm();
        button.disabled = true;
        try {
            await api('POST', '/api/v1/atx/' + viewer.session.uuid + '/trigger', { action });
            toast(done);
        } catch (err) { toastError(err); }
        button.disabled = false;
    });
    return button;
}

export const portPanel = {
    title: viewer => (viewer.session.port ? viewer.session.port.name : 'Port'),

    build(viewer) {
        const connections = CONNECTIONS.map(([name, symbol, part, state]) => {
            const box = h('button', { class: 'v-connection', 'aria-label': name, onclick: () => openPortSettings(viewer.session.uuid, part) }, icon(symbol));
            return { part, state, box, el: h('div', null, box, h('small', null, name)) };
        });
        const offLegend = h('span', null, h('span', { class: 'status-dot dashed' }), 'Disabled');
        const line = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
        line.setAttribute('viewBox', '0 0 72 16');
        line.setAttribute('class', 'v-spark');
        line.setAttribute('aria-hidden', 'true');
        const curve = document.createElementNS('http://www.w3.org/2000/svg', 'polyline');
        line.append(curve);

        const facts = {
            status: row('Status'), control: row('In control'), resolution: row('Resolution'), stream: row('Stream'),
            delay: row('Network delay', line), bits: row('Bitrate'), drive: row('USB drive'), firmware: row('Firmware'), id: row('Port ID')
        };
        const powerDot = h('span', { class: 'status-dot' }), powerText = h('span');
        const diskDot = h('span', { class: 'status-dot', title: 'Disk light' });
        const powerButtons = h('div', { class: 'v-buttons even' },
            powerButton(viewer, 'Press', 'power_click', 'Power button pressed'),
            powerButton(viewer, 'Hold', 'power_hold', 'Power button held'),
            powerButton(viewer, 'Reset', 'reset_click', 'Reset button pressed'));
        const power = h('section', null,
            h('div', { class: 'v-section-head' }, h('h3', null, 'Power'), h('span', { class: 'v-light' }, diskDot, 'Disk'), h('span', { class: 'v-light' }, powerDot, powerText)),
            powerButtons);
        const wakeButton = h('button', { class: 'v-btn', onclick: async () => {
            wakeButton.disabled = true;
            try {
                await api('POST', '/api/v1/ports/' + viewer.session.uuid + '/wake');
                toast('Wake-up packet sent, the computer may need a minute');
            } catch (err) { toastError(err); }
            wakeButton.disabled = false;
        } }, 'Wake up');
        const wakeMAC = h('span', { class: 'v-quiet' });
        const wake = h('section', null,
            h('div', { class: 'v-section-head' }, h('h3', null, 'Wake-on-LAN'), wakeMAC),
            h('div', { class: 'v-buttons even' }, wakeButton));
        const resumeButton = h('button', { class: 'v-link', onclick: () => continueAgents(viewer.session.uuid) }, 'Let them continue');
        const resume = h('p', { class: 'v-note' }, 'Agents may not do anything here since somebody took over. ', resumeButton);
        const parts = h('dl');
        const settings = h('button', { class: 'v-btn', onclick: () => openPortSettings(viewer.session.uuid) }, 'Port settings');

        facts.id.value.append(h('button', { class: 'v-link plain', title: 'Copy the whole ID', onclick: () => {
            copyText(viewer.session.uuid).then(() => toast('ID copied'), toastError);
        } }, viewer.session.uuid.slice(0, 8)));

        const el = h('div', null,
            h('div', { class: 'v-connections' }, connections.map(c => c.el)),
            h('div', { class: 'v-legend' }, h('span', null, h('span', { class: 'status-dot on' }), 'Connected'),
                h('span', null, h('span', { class: 'status-dot hollow' }), 'Disconnected'), offLegend),
            h('dl', null, Object.values(facts).map(f => f.el)),
            resume, power, wake,
            h('details', null, h('summary', null, h('h3', null, 'Hardware'), icon('down', 16)), parts),
            h('section', { class: 'v-buttons stacked' }, settings, h('button', { class: 'v-btn danger', onclick: () => viewer.go('') }, 'Disconnect')));

        let partsKey = '';
        function update() {
            const session = viewer.session, port = session && session.port;
            if (!port) return;
            const maySet = account.administration && !port.temporary;
            for (const c of connections) {
                const off = isOff(port, c.part);
                const [on, text] = off ? [false, 'Disabled in the settings of this port']
                    : port.state === 'disconnected' ? [false, 'The port unit is not connected'] : c.state(port);
                c.box.classList.toggle('on', on);
                c.box.classList.toggle('off', off);
                c.box.disabled = !maySet;
                if (c.box.title !== text) c.box.title = text;
            }
            show(offLegend, (port.not_connected || []).length > 0);
            const state = PORT_STATES[port.state];
            setText(facts.status.value, port.state === 'ready' ? 'Online' : state.text);
            facts.status.value.className = 'state-' + port.state;
            setText(facts.control.value, control(port, session));
            show(resume, !!(port.control && port.control.paused));
            setText(facts.resolution.value, resolution(port, session));
            setText(facts.stream.value, stream(session));
            facts.stream.value.title = (session.video && session.video.encoder) || '';
            setText(facts.drive.value, driveText(port));
            setText(facts.firmware.value, port.firmware || '–');
            show(settings, maySet);
            show(power, portWorks(port, 'power') && !isOff(port, 'power'));
            show(powerButtons, account.may('power', port.uuid));
            show(wake, !!port.wake_mac && account.may('power', port.uuid));
            setText(wakeMAC, port.wake_mac || '');
            show(resumeButton, account.may('input', port.uuid));
            powerDot.className = 'status-dot ' + (port.lights.power ? 'on' : 'hollow');
            diskDot.className = 'status-dot ' + (port.lights.hdd ? 'warn' : 'hollow');
            setText(powerText, port.lights.power ? 'Computer on' : 'Light off');
            const list = hardware(port).filter(([, value]) => value);
            const key = JSON.stringify(list);
            if (key !== partsKey) {
                partsKey = key;
                parts.replaceChildren(...list.map(([name, value]) => h('div', { class: 'v-fact' }, h('dt', null, name), h('dd', null, String(value)))));
            }
        }
        function tick() {
            const { delay, bits } = viewer.session.video.stats;
            setText(facts.delay.value, delay === null ? '–' : (delay < 10 ? delay.toFixed(1) : Math.round(delay)) + ' ms');
            setText(facts.bits.value, bits === null ? '–' : formatBits(bits));
            curve.setAttribute('points', sparkline(viewer.delays));
        }
        update();
        return { el, update, tick };
    }
};
