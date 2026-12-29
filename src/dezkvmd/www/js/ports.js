/*
    ports.js — the KVM ports: what the page knows about them, the texts for
    their states and the dialog with the settings of a port

    Everything follows the event channel (live.js). The fields of a port are
    those of PortView in mod/dezkvm/state.go.
*/
import { h, api, toastError, confirmBox, openModal, closeModal } from './util.js';
import { live } from './live.js';
import { machineNames, setMachine } from './machines.js';

let list = [];                // sorted by name
const listeners = new Set();  // called with the uuid of the changed port, or null for all

// The user of this page, see handleAccount in auth_handlers.go
export const account = {
    id: '', name: '', terminal: false, administration: false,
    ports: {}, // ID of a port or '*' -> permissions, not for admins
    may: (permission, port) => account.administration ||
        ['*', port].some(id => (account.ports[id] || []).includes(permission)),
    mayAnywhere: permission => account.administration ||
        Object.values(account.ports).some(list => list.includes(permission))
};
export const setAccount = now => Object.assign(account, now, { ports: now.ports || {} });
export const host = { name: '', port: 0 }; // fields of hostView in settings_handlers.go

export const ports = {
    get all() { return list; },
    loaded: false,
    find: uuid => list.find(p => p.uuid === uuid),
    onChange(fn) { listeners.add(fn); return () => listeners.delete(fn); }
};

function changed(uuid) {
    list.sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }) || a.uuid.localeCompare(b.uuid));
    listeners.forEach(fn => {
        try { fn(uuid); } catch (e) { console.error('Ports:', e); }
    });
}

/* --------------------------------------------------------------- texts */

export const PORT_STATES = {
    ready:        { text: 'Ready',         dot: 'on' },
    starting:     { text: 'Starting…',     dot: 'busy' },
    limited:      { text: 'Limited',       dot: 'warn' },
    failed:       { text: 'Not working',   dot: 'bad' },
    disconnected: { text: 'Disconnected', dot: '' }
};
const PART_NAMES = {
    keyboard: 'Keyboard and mouse',
    power: 'Power buttons and USB switch',
    video: 'Video',
    sound: 'Sound',
    drive: 'USB drive'
};
export const DRIVE_WITH_KVM = 1;
export const DRIVE_WITH_COMPUTER = 2;

export function portWorks(port, part) {
    return !!(port && port.parts[part] && port.parts[part].state === 'ready');
}

// Switched off in the settings, because the computer has no cable for it
export const isOff = (port, part) => !!port && (port.not_connected || []).includes(part);

// A session makes sense as soon as there is a picture or a keyboard. Without
// both there are still the power buttons and the USB drive.
export function canConnect(port) {
    return portWorks(port, 'video') || portWorks(port, 'keyboard') ||
        port.state !== 'disconnected' && isOff(port, 'video') && isOff(port, 'keyboard');
}

// What is wrong with a port, one text per part
export function portProblems(port) {
    if (port.state === 'disconnected') return [];
    return Object.keys(PART_NAMES).filter(part => {
        const p = port.parts[part];
        return p && p.reason && (p.state === 'failed' || p.state === 'absent');
    }).map(part => PART_NAMES[part] + ': ' + port.parts[part].reason);
}

// Who has the USB drive
export function driveText(port) {
    if (port.state === 'disconnected') return '–';
    if (isOff(port, 'drive')) return 'Disabled';
    if (!port.parts.drive) return 'None';
    if (port.drive_job) return port.drive_job[0].toUpperCase() + port.drive_job.slice(1);
    if (port.receiving) return 'Receives files';
    if (port.usb_mass_storage_side === DRIVE_WITH_COMPUTER) return 'With the computer';
    if (port.usb_mass_storage_side === DRIVE_WITH_KVM) return 'With the KVM';
    return '–';
}

// Why there is no picture, '' if there is one
export function pictureProblem(port) {
    if (port.state === 'disconnected') return 'Disconnected';
    if (isOff(port, 'video')) return 'Disabled in the settings';
    if (!portWorks(port, 'video')) return port.parts.video.state === 'starting' ? 'Video is starting…' : 'No video';
    return port.signal === 'none' ? 'No signal or black screen' : '';
}

export function warningText(warning) {
    let text = 'The USB connection of this port was lost ' + warning.drops + ' times in ' + warning.minutes + ' minutes';
    if (warning.cause === 'drive_switch') text += ', right after its USB drive was switched';
    if (warning.cause === 'video_start') text += ', right after the video was started';
    return text + '. The wiring is probably bad: replace the USB cable. Behind a USB hub, use one with its own power supply.';
}

/* ------------------------------------------------------------- actions */

export function dismissWarning(uuid) {
    api('POST', '/api/v1/ports/' + uuid + '/dismiss_warning').catch(toastError);
}

// After somebody took over from an agent
export function continueAgents(uuid) {
    api('POST', '/api/v1/ports/' + uuid + '/continue_agents').catch(toastError);
}

export async function forgetPort(uuid) {
    const port = ports.find(uuid);
    if (!port) return;
    const sure = await confirmBox({
        title: 'Forget this port?', action: 'Forget', danger: true,
        text: 'The name and the settings of "' + port.name + '" are deleted.'
    });
    if (sure) api('DELETE', '/api/v1/ports/' + uuid).catch(toastError);
}

// What can be switched off: the names of settings.Parts
const SWITCHES = [
    ['video', 'Screen (HDMI)'], ['sound', 'Sound (HDMI)'], ['keyboard', 'Keyboard and mouse'],
    ['drive', 'USB drive'], ['power', 'Power buttons and light']
];

// part is the switch that gets the focus
export function openPortSettings(uuid, part) {
    const port = ports.find(uuid);
    if (!port) return;
    const driveGone = port.state !== 'disconnected' && port.parts.drive && port.parts.drive.state === 'absent';
    const name = h('input', { type: 'text', id: 'psName', autocomplete: 'off', value: port.name });
    const machine = h('select', { id: 'psMachine' }, Object.entries(machineNames).map(([id, text]) => h('option', { value: id }, text)));
    machine.value = port.machine;
    const drive = h('select', { id: 'psDrive' },
        h('option', { value: '' }, 'Leave it where it is'),
        h('option', { value: 'kvm' }, 'Connect it to this host'),
        h('option', { value: 'computer' }, 'Connect it to the remote computer'));
    drive.value = port.drive_on_start;
    const mac = h('input', { type: 'text', id: 'psMAC', autocomplete: 'off', spellcheck: 'false', placeholder: '00:1A:2B:3C:4D:5E', value: port.wake_mac });
    const noDrive = h('input', { type: 'checkbox', id: 'psNoDrive' });
    const error = h('div', { class: 'mt-error', role: 'alert' });
    const switches = {};
    const update = () => {
        switches.sound.disabled = !switches.video.checked;
        drive.disabled = !switches.drive.checked;
    };
    const switchRows = SWITCHES.map(([id, text]) => {
        switches[id] = h('input', { type: 'checkbox', id: 'psUse-' + id, checked: !isOff(port, id), onchange: update });
        return h('div', { class: 'ui checkbox tick' }, switches[id], h('label', { for: 'psUse-' + id }, text));
    });
    update();

    const box = h('form', { class: 'ui small modal', role: 'dialog', 'aria-label': 'Port settings' },
        h('div', { class: 'header' }, 'Port settings'),
        h('div', { class: 'content hs-form' },
            h('label', { class: 'mt-field-label', for: 'psName' }, 'Name'), name,
            h('label', { class: 'mt-field-label', for: 'psMachine' }, 'Remote computer'), machine,
            h('small', null, 'Sets the shortcuts, Ctrl and Cmd, and the direction of scrolling in the viewer.'),
            h('div', { class: 'mt-field-label' }, 'Connected to the computer'), h('div', { class: 'ps-switches' }, switchRows),
            h('small', null, 'Switch off what has no cable, such as the power buttons of a small PC. It is not used then, and scripts and AI agents are told that it is not connected.'),
            h('label', { class: 'mt-field-label', for: 'psDrive' }, 'USB drive when the port unit starts'), drive,
            driveGone && h('div', { class: 'ui checkbox' }, noDrive,
                h('label', { for: 'psNoDrive' }, 'The USB drive was taken out, stop looking for it')),
            h('label', { class: 'mt-field-label', for: 'psMAC' }, 'MAC address of the computer, for Wake-on-LAN'), mac,
            h('small', null, 'On Windows, “ipconfig /all” shows it as the physical address. The computer has to be on the same network, with Wake-on-LAN switched on in its BIOS and system.'),
            h('small', null, 'USB position ' + (port.usb_path || 'unknown') + ', ID ' + port.uuid),
            error),
        h('div', { class: 'actions' },
            h('button', { class: 'ui basic button cancel', type: 'button' }, 'Cancel'),
            h('button', { class: 'ui primary button', type: 'submit' }, 'Save')));
    box.addEventListener('submit', async e => {
        e.preventDefault();
        try {
            await api('POST', '/api/v1/ports/' + uuid, {
                name: name.value, drive_on_start: drive.value, wake_mac: mac.value, no_drive: noDrive.checked,
                not_connected: SWITCHES.map(([id]) => id).filter(id => !switches[id].checked)
            });
            if (machine.value !== port.machine) await setMachine(uuid, machine.value);
            closeModal(box);
        } catch (err) {
            error.textContent = err.message;
        }
    });
    openModal(box, { onHidden: () => setTimeout(() => box.remove()) });
    if (part) switches[part].focus(); else name.select();
}

/* -------------------------------------------------------------- events */

live.on('hello', data => {
    setAccount(data.account);
    list = data.ports || [];
    Object.assign(host, data.host);
    ports.loaded = true;
    changed(null);
});
live.on('host', now => Object.assign(host, now));
live.on('port', port => {
    const index = list.findIndex(p => p.uuid === port.uuid);
    if (index >= 0) list[index] = port; else list.push(port);
    changed(port.uuid);
});
live.on('port_removed', (_, uuid) => {
    list = list.filter(p => p.uuid !== uuid);
    changed(uuid);
});
live.on('lights', (lights, uuid) => {
    const port = ports.find(uuid);
    if (!port) return;
    port.lights = lights;
    changed(uuid);
});
