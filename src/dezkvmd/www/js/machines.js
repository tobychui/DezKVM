/*
    machines.js — what the remote computer is: Windows, a Mac or Linux, and
    the settings that fit it. The names are those of Machines in
    mod/dezkvm/typedef.go.

    Choosing one sets the shortcuts and the direction of scrolling. Whether
    Ctrl and Cmd change places also depends on the computer in front of the
    user, so every browser works that out by itself.
*/
import { api } from './util.js';

const MACHINES = {
    windows: {
        name: 'Windows', symbol: 'windows', meta: 'Win', alt: 'Alt',
        shortcuts: ['ControlLeft+AltLeft+Delete', 'AltLeft+Tab', 'MetaLeft+KeyL', 'ControlLeft+ShiftLeft+Escape']
    },
    mac: {
        name: 'Mac', symbol: 'mac', meta: 'Cmd', alt: 'Option',
        shortcuts: ['MetaLeft+Tab', 'MetaLeft+Space', 'MetaLeft+AltLeft+Escape', 'ControlLeft+MetaLeft+KeyQ', 'MetaLeft+ShiftLeft+Digit5']
    },
    linux: {
        name: 'Linux desktop', symbol: 'linux', meta: 'Super', alt: 'Alt',
        shortcuts: ['MetaLeft', 'AltLeft+Tab', 'ControlLeft+AltLeft+KeyT', 'MetaLeft+KeyL', 'ControlLeft+AltLeft+Delete']
    },
    terminal: {
        name: 'Linux terminal', symbol: 'terminal', meta: 'Super', alt: 'Alt',
        shortcuts: ['ControlLeft+KeyC', 'ControlLeft+AltLeft+F1', 'ControlLeft+AltLeft+F2', 'ControlLeft+AltLeft+F3', 'ControlLeft+AltLeft+Delete']
    }
};

export const machineNames = { '': 'Not set', ...Object.fromEntries(Object.entries(MACHINES).map(([id, m]) => [id, m.name])) };
export const machineName = id => (MACHINES[id] ? MACHINES[id].name : '');
export const machineSymbol = id => (MACHINES[id] || { symbol: 'screen' }).symbol;
export const usualShortcuts = id => (MACHINES[id] || MACHINES.windows).shortcuts;

// The computer with this browser. An iPad says that it is a Mac, and has the
// keys of one.
const ownMac = /Mac|iPhone|iPad/.test((navigator.userAgentData && navigator.userAgentData.platform) || navigator.platform || '');

// A text console uses Ctrl for its own commands, on a Mac too, so nothing
// changes places there.
const automatic = machine => !!machine && machine !== 'terminal' && (machine === 'mac') !== ownMac;
export const swapsKeys = prefs => prefs.swap_keys === 'on' || prefs.swap_keys !== 'off' && automatic(prefs.machine);

// What "Automatic" comes to on this computer
export function swapText(machine) {
    if (!machine) return 'Automatic needs to know the kind of computer, see above';
    if (automatic(machine)) return ownMac ? 'Automatic: on, you are on a Mac and the remote computer is not' : 'Automatic: on, the remote computer is a Mac and yours is not';
    return 'Automatic: off, both computers use the same keys';
}

// The settings that change with the kind of computer. Shortcuts that somebody
// put together stay.
export function presetFor(machine, prefs) {
    const changes = { machine, swap_keys: 'auto', invert_scroll_direction: machine === 'mac' };
    const now = (prefs.shortcuts || []).join(' ');
    if (!now || Object.values(MACHINES).some(m => m.shortcuts.join(' ') === now)) changes.shortcuts = [...usualShortcuts(machine)];
    return changes;
}

// For a port without a session
export async function setMachine(uuid, machine) {
    const url = '/api/v1/preferences/' + uuid;
    await api('POST', url, presetFor(machine, await api('GET', url)));
}

/* The names of two keys. There is only one viewer, so one computer counts. */
let current = '';
export function useMachine(id) { current = id || ''; }
export function modifierName(code) {
    const m = MACHINES[current] || MACHINES.windows;
    const name = /^Meta/.test(code) ? m.meta : /^Alt/.test(code) ? m.alt : '';
    return name && (code.endsWith('Right') ? 'Right ' : '') + name;
}
