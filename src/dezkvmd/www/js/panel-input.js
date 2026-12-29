/*
    panel-input.js — the settings of a port for keyboard and mouse, and the
    reminder to eject the USB drive

    Most are stored on the host with the port. The local cursor and the reminder
    belong to this browser.
*/
import { h, setText, show, toast, toastError } from './util.js';
import { icon } from './icons.js';
import { account } from './ports.js';
import { viewSettings } from './session.js';
import { layouts, layout } from './layouts.js';
import { machineNames, presetFor, swapText, usualShortcuts } from './machines.js';
import { knownKey, keyName, shortcutName, MAX_KEYS } from './input.js';
import { magicKeys, magicKeyName } from './magic-key.js';
import { toggle, segments, slider, heading, fixed } from './setting-rows.js';

const MAX_SHORTCUTS = 24;

/* ------------------------------------------------------------- computer */

function machineRows(viewer, save) {
    const { prefs } = viewer.session;
    const list = h('select', { onchange: () => save(presetFor(list.value, prefs)) }, Object.entries(machineNames).map(([id, name]) => h('option', { value: id }, name)));
    return [heading('Remote computer'),
        { el: h('div', { class: 'v-stack' }, h('label', { class: 'v-setting' }, 'System', list),
            h('p', { class: 'v-note' }, 'Sets the shortcuts, the names of the keys, Ctrl and Cmd, and the direction of scrolling. You can change each of them below.')),
        update() { list.value = prefs.machine || ''; } }];
}

/* ------------------------------------------------------------- keyboard */

// Records a shortcut: all keys that are held down together
function recorder(done) {
    let keys = null;
    const idle = '+ Shortcut';
    const button = h('button', { class: 'v-chip add', onclick: () => { keys = []; button.classList.add('on'); button.textContent = 'Press the keys now…'; } }, idle);
    const stop = () => { keys = null; button.classList.remove('on'); button.textContent = idle; };
    button.addEventListener('keydown', e => {
        if (!keys) return;
        e.preventDefault();
        e.stopPropagation();
        if (e.code === 'Escape' && !keys.length) { stop(); return; }
        if (e.repeat || !knownKey(e.code) || keys.includes(e.code) || keys.length >= MAX_KEYS) return;
        keys.push(e.code);
        button.textContent = keys.map(keyName).join(' + ');
    });
    button.addEventListener('keyup', e => {
        if (!keys || !keys.length) return;
        e.preventDefault();
        const shortcut = keys.join('+');
        stop();
        done(shortcut);
    });
    button.addEventListener('blur', () => { if (keys) stop(); });
    return button;
}

// The key for combinations that this computer or its browser keeps for itself
function magicRow(prefs, save) {
    const chosen = () => (prefs.magic_key === 'off' ? '' : prefs.magic_key || '');
    const list = h('select', { onchange: () => save({ magic_key: list.value || 'off' }) });
    const note = h('p', { class: 'v-note' }, 'Sends combinations that your own computer or browser keeps for itself.');
    const steps = h('ul', { class: 'v-steps' });
    let key = '';
    return {
        el: h('div', { class: 'v-stack' }, h('label', { class: 'v-setting' }, 'Magic key', list), note, steps),
        update() {
            const code = chosen(), now = code + ' ' + prefs.machine;
            show(note, !code);
            show(steps, !!code);
            if (key === now) { list.value = code; return; }
            key = now;
            list.replaceChildren(h('option', { value: '' }, 'Off'), ...magicKeys(code).map(c => h('option', { value: c }, magicKeyName(c))));
            list.value = code;
            const kbd = c => h('kbd', null, keyName(c)), magic = () => h('kbd', null, magicKeyName(code));
            steps.replaceChildren(
                h('li', null, 'Press ', magic(), ', then up to ' + MAX_KEYS + ' keys one after the other, for example ', kbd('ControlLeft'), ', ', kbd('AltLeft'), ' and ', kbd('Delete'), '.'),
                h('li', null, 'Press ', magic(), ' again: all of them go out together.'),
                h('li', null, kbd('Backspace'), ' takes the last key out. With none left, ', magic(), ' cancels.'),
                h('li', null, magic(), ' does nothing else while it is the magic key.'));
        }
    };
}

function keyboardRows(viewer, save) {
    const { session } = viewer, { prefs } = session;
    const chips = h('div', { class: 'v-chips' });
    const add = recorder(shortcut => {
        const list = session.shortcuts;
        if (list.includes(shortcut)) return;
        if (list.length >= MAX_SHORTCUTS) { toast('There is no room for more shortcuts.', 'warning'); return; }
        save({ shortcuts: [...list, shortcut] });
    });
    const defaults = h('button', { class: 'v-link', onclick: () => save({ shortcuts: [...usualShortcuts(prefs.machine)] }) }, 'Back to the usual ones');
    let key = '';
    const shortcuts = {
        el: h('div', { class: 'v-stack' }, h('span', null, 'Shortcuts'), chips,
            h('p', { class: 'v-note' }, 'A click sends the keys to the remote computer.'), defaults),
        update() {
            const now = session.shortcuts.join(' ');
            show(defaults, now !== usualShortcuts(prefs.machine).join(' '));
            const names = now + ' ' + layout().id + ' ' + prefs.machine;
            if (names === key && chips.childElementCount) return;
            key = names;
            chips.replaceChildren(...session.shortcuts.map(s => h('span', { class: 'v-chip split' },
                h('button', { title: 'Send', onclick: () => session.input.combination(s.split('+')) }, shortcutName(s)),
                h('button', { title: 'Remove', 'aria-label': 'Remove ' + shortcutName(s), onclick: () => save({ shortcuts: session.shortcuts.filter(o => o !== s) }) }, icon('close', 10)))),
            add);
        }
    };
    const swapNote = h('p', { class: 'v-note' });
    const swapKeys = segments('Swap Ctrl and Cmd', { auto: 'Automatic', on: 'On', off: 'Off' }, () => prefs.swap_keys || 'auto', value => save({ swap_keys: value }));
    swapKeys.el.className = 'v-stack';
    swapKeys.el.append(swapNote);
    const swap = { el: swapKeys.el, update() {
        swapKeys.update();
        setText(swapNote, swapText(prefs.machine));
        show(swapNote, (prefs.swap_keys || 'auto') === 'auto');
    } };
    const layoutList = h('select', { onchange: () => save({ keyboard_layout: layoutList.value }) }, layouts().map(l => h('option', { value: l.id }, l.name)));
    return [heading('Keyboard'),
        { el: h('div', null, h('label', { class: 'v-setting' }, 'Layout', layoutList), h('p', { class: 'v-note' }, 'The one that is set on the remote computer')),
            update() { layoutList.value = layout().id; } },
        shortcuts,
        magicRow(prefs, save),
        swap,
        toggle('Ask before pasting', 'Ctrl+V can type the text of your clipboard', () => prefs.ask_on_paste, on => save({ ask_on_paste: on }))];
}

/* ---------------------------------------------------------------- mouse */

export const cursorRow = viewer => toggle('Show the local cursor', '', () => viewSettings.localCursor, on => { viewSettings.localCursor = on; viewer.applyView(); });

function mouseRows(viewer, save) {
    const { session } = viewer, { prefs } = session;
    const reset = h('button', { class: 'v-btn', onclick: async () => {
        const answer = await session.input.reset();
        if (answer === 'ok') toast('Keyboard and mouse were reset'); else toast('The keyboard chip did not answer.', 'error');
    } }, 'Reset keyboard and mouse');
    const speed = slider('Mouse speed', 1, 10, 1, '', () => prefs.relative_mouse_sensitivity || 5, value => save({ relative_mouse_sensitivity: value }));
    const mode = segments('Mode', { absolute: 'Absolute', relative: 'Relative' }, () => (prefs.enable_relative_mouse_mode ? 'relative' : 'absolute'),
        value => save({ enable_relative_mouse_mode: value === 'relative' }));
    return [heading('Mouse'), mode,
        { el: speed.el, update() { show(speed.el, !!prefs.enable_relative_mouse_mode); speed.update(); } },
        slider('Scroll speed', 1, 10, 1, '', () => prefs.scroll_sensitivity || 1, value => save({ scroll_sensitivity: value })),
        cursorRow(viewer),
        toggle('Reverse scrolling', 'For a Mac with “natural” scrolling', () => prefs.invert_scroll_direction, on => save({ invert_scroll_direction: on })),
        toggle('Keep the screen awake', 'Moves the mouse a little after 30 seconds without input', () => prefs.enable_mouse_jiggler, on => save({ enable_mouse_jiggler: on })),
        fixed(reset)];
}

/* ---------------------------------------------------------------- drive */

export function driveRows(viewer) {
    if (!account.may('files', viewer.session.uuid)) return [];
    return [heading('USB drive'),
        toggle('Remind me to eject it', 'Before the KVM takes it from the computer', () => viewSettings.ejectReminder, on => { viewSettings.ejectReminder = on; })];
}

export const inputPanel = {
    title: () => 'Keyboard and mouse',

    build(viewer) {
        const save = changes => viewer.session.save(changes).catch(err => { toastError(err); viewer.update(); });
        const el = h('div', { class: 'v-settings' });
        let rows = [];
        function update() {
            if (el.hidden || !viewer.mayType) return;
            if (!rows.length) {
                rows = [...machineRows(viewer, save), ...keyboardRows(viewer, save), ...mouseRows(viewer, save), ...driveRows(viewer)];
                el.replaceChildren(...rows.map(row => row.el));
            }
            rows.forEach(row => row.update());
        }
        return { el, update, opened: update };
    }
};
