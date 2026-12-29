/*
    page-ports.js — all ports with their pictures, states and settings
*/
import { h, api, setText, show, toast, toastError } from './util.js';
import { icon } from './icons.js';
import {
    ports, account, PORT_STATES, portWorks, isOff, canConnect, portProblems, driveText, warningText,
    dismissWarning, forgetPort, openPortSettings
} from './ports.js';
import { machineNames, setMachine } from './machines.js';
import { newPage, fact, facts } from './page.js';
import { newPortPictures, newPortGrid } from './port-pictures.js';

const PICTURE_MS = 10000;
const pictures = newPortPictures(PICTURE_MS);

const resolutionText = port => (portWorks(port, 'video') && port.video_resolution_width
    ? port.video_resolution_width + ' × ' + port.video_resolution_height + ' @ ' + port.video_framerate + ' Hz' : '');

export function usedBy(port) {
    const names = (port.people || []).map(p => p.name + (p.watching ? ' (watches)' : ''));
    if (port.control.agent) names.unshift(port.control.agent + (port.control.script ? ' (script)' : ' (agent)'));
    return names.join(', ');
}

function newCard(uuid) {
    const picture = pictures.of(uuid);
    const link = h('a', { class: 'kp-picture', tabindex: '-1', 'aria-hidden': 'true' }, picture.el);
    const dot = h('span', { class: 'status-dot' }), name = h('b'), state = h('small');
    const settings = h('button', { class: 'v-icon-btn', title: 'Port settings', 'aria-label': 'Port settings', onclick: () => openPortSettings(uuid) }, icon('gear', 17));
    const machine = h('select', { 'aria-label': 'Remote computer', onchange: () => {
        machine.disabled = true;
        setMachine(uuid, machine.value).catch(toastError).finally(() => { machine.disabled = false; });
    } }, Object.entries(machineNames).map(([id, text]) => h('option', { value: id }, text)));
    const list = { computer: fact('Remote computer'), power: fact('Power light'), picture: fact('Picture'), keyboard: fact('Keyboard'), drive: fact('USB drive'), users: fact('In use by') };
    list.computer.value.append(machine);
    const connect = h('a', { class: 'v-btn primary' }, 'Connect');
    const wake = h('button', { class: 'v-btn', onclick: async () => {
        wake.disabled = true;
        try {
            await api('POST', '/api/v1/ports/' + uuid + '/wake');
            toast('Wake-up packet sent, the computer may need a minute');
        } catch (err) { toastError(err); }
        wake.disabled = false;
    } }, 'Wake up');
    const notes = h('div', { class: 'kp-notes' }), buttons = h('footer', null, wake, connect);
    let notesKey = '';

    function drawNotes(port) {
        const gone = port.state === 'disconnected', problems = portProblems(port);
        // They hold buttons, so they are only built again when they change
        const key = JSON.stringify([problems, port.warning, gone, account.administration, account.may('input', uuid)]);
        if (key === notesKey) return;
        notesKey = key;
        notes.replaceChildren(...[
            port.warning && h('div', { class: 'note warn' }, warningText(port.warning), ' ',
                account.may('input', uuid) && h('button', { class: 'v-link', onclick: () => dismissWarning(uuid) }, 'Dismiss')),
            ...problems.map(text => h('div', { class: 'note' }, text)),
            gone && h('div', { class: 'note' }, 'Plug the port unit in to use it again. It keeps its name and settings. ',
                account.administration && h('button', { class: 'v-link', onclick: () => forgetPort(uuid) }, 'Forget this port'))
        ].filter(Boolean));
        show(notes, notes.childElementCount > 0);
    }

    return {
        el: h('article', { class: 'kp' }, link, h('header', null, dot, h('span', { class: 'row-text' }, name, state), settings),
            facts(Object.values(list)), notes, buttons),
        update(port) {
            const gone = port.state === 'disconnected', open = canConnect(port), known = PORT_STATES[port.state];
            picture.update(port);
            for (const a of [link, connect]) if (open) a.href = '#/port/' + uuid; else a.removeAttribute('href');
            connect.classList.toggle('off', !open);
            dot.className = 'status-dot ' + known.dot;
            setText(name, port.name);
            setText(state, known.text);
            show(settings, account.administration && !port.temporary);
            if (document.activeElement !== machine) machine.value = port.machine || '';
            const mayInput = account.may('input', uuid);
            show(machine, mayInput);
            if (!mayInput) list.computer.set(machineNames[port.machine || '']);
            else if (!list.computer.value.contains(machine)) list.computer.value.replaceChildren(machine);
            list.power.set(gone ? '' : isOff(port, 'power') ? 'Disabled' : port.lights.power ? 'On' : 'Off');
            list.picture.set(isOff(port, 'video') ? 'Disabled' : resolutionText(port));
            list.keyboard.set(isOff(port, 'keyboard') ? 'Disabled' : !portWorks(port, 'keyboard') ? '' : { connected: 'Connected', none: 'Disconnected' }[port.keyboard_host]);
            list.drive.set(driveText(port));
            list.users.set(usedBy(port) || 'Nobody');
            show(wake, !!port.wake_mac && !gone && account.may('power', uuid));
            show(buttons, !gone);
            drawNotes(port);
        }
    };
}

export const portsPage = {
    title: 'KVM ports',
    build() {
        const grid = h('div', { class: 'kp-grid' }), none = h('p', { class: 'v-note', hidden: true });
        const drawCards = newPortGrid(grid, newCard, pictures);
        const draw = () => {
            if (!ports.loaded) return;
            show(none, !ports.all.length);
            setText(none, noPorts());
            drawCards();
        };
        ports.onChange(draw);
        draw();
        return newPage(this.title, null, grid, none).el;
    },
    setVisible: pictures.setVisible
};

export const noPorts = () => (account.administration ? 'No port unit found yet. Plug one in, it shows up here by itself.'
    : 'There is no port for you yet. An admin can allow you to use one, it shows up here by itself.');
