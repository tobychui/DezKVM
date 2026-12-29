/*
    host-developer.js — the developer settings: setting up and resetting the
    CH9329 keyboard chip of a port unit that somebody built or repairs. The
    defaults of the machine and the factory reset are in host-machine.js.

    A warning comes first, and a reset asks twice. Backend:
    developer_handlers.go and mod/kvmhid/setup.go.

    The reset by hand and its photo are from
    https://github.com/hartzell/dezkvm-go-resetter (GPL-3.0). The drawing shows
    the pins of the datasheet, which are the same on every board.
*/
import { h, api, show, setText, toastError, confirmBox, openModal, closeModal, submitting } from './util.js';
import { icon } from './icons.js';
import { ports } from './ports.js';
import { newList, row, fact, facts, part, button } from './page.js';
import { newMachineDefaults, newFactoryReset } from './host-machine.js';

const RESET_WORD = 'RESET'; // resetWord in developer_handlers.go
const RESETTER = 'https://github.com/hartzell/dezkvm-go-resetter';

let accepted = false; // until the page is loaded again

const points = list => h('ul', { class: 'dv-points' }, list.filter(Boolean).map(text => h('li', null, text)));

/* --------------------------------------------------------- the warning */

function newWarning(enter) {
    const box = h('input', { type: 'checkbox', id: 'dvRisk', onchange: () => { go.disabled = !box.checked; } });
    const go = h('button', { class: 'v-btn danger', type: 'button', disabled: true, onclick: enter }, 'Open the developer settings');
    return h('div', { class: 'dv-risk' },
        h('h3', null, icon('warning', 20), 'These tools can damage your hardware and delete everything'),
        h('p', null, 'They are for people who build or repair a port unit, or prepare a board for others. A KVM that works needs nothing from here.'),
        points([
            'The factory reset deletes all settings, users and keys of this host.',
            'Wrong settings leave a port without keyboard and mouse until its chip is set up again.',
            'The reset by hand needs a wire on the open circuit board. A slip can destroy the port unit, the computer or this host.',
            'Nobody can undo this for you from a distance. You do it at your own risk.'
        ]),
        h('label', { class: 'v-check', for: 'dvRisk' }, box, 'I understand the risk and know what I am doing'),
        go);
}

/* ---------------------------------------------------- the two questions */

// Resolves to true after the word was typed
function typeToConfirm({ title, text, action }) {
    return new Promise(resolve => {
        let sure = false;
        const word = h('input', { type: 'text', id: 'dvWord', autocomplete: 'off', spellcheck: 'false', oninput: () => { go.disabled = word.value.trim() !== RESET_WORD; } });
        const go = h('button', { class: 'ui red button', type: 'submit', disabled: true }, action);
        const box = h('form', { class: 'ui tiny modal', role: 'alertdialog', 'aria-label': title },
            h('div', { class: 'header' }, title),
            h('div', { class: 'content hs-form' }, h('p', null, text),
                h('label', { class: 'mt-field-label', for: 'dvWord' }, 'Type ' + RESET_WORD + ' to go on'), word, h('div', { class: 'mt-error', role: 'alert' })),
            h('div', { class: 'actions' }, h('button', { class: 'ui basic button cancel', type: 'button' }, 'Cancel'), go));
        submitting(box, async () => { sure = true; closeModal(box); });
        openModal(box, { onHidden: () => { resolve(sure); setTimeout(() => box.remove()); } });
    });
}

const askTwice = async (first, second) =>
    await confirmBox({ ...first, text: points(first.text), action: 'Continue', danger: true }) && typeToConfirm(second);

/* ------------------------------------------------------------ the chip */

const MODES = ['keyboard, mouse and a custom device', 'only a keyboard', 'keyboard and mouse', 'only a custom device'];

// What the state of a chip means: a colour, a headline and what to do
function verdict(s) {
    if (!s.baud) {
        return ['bad', 'The chip does not answer', 'It gets its power from the USB cable to the computer: is that one plugged in, and the computer on? ' +
            'Unplug it for a few seconds and check again. If that does not help, the reset by hand below is what is left.'];
    }
    if (s.baud !== s.stored_baud) {
        return ['warn', 'New settings are stored, but not used yet', 'Unplug the USB cable to the computer for a few seconds, that is where the chip gets its power from. Then check again.'];
    }
    if (s.right && s.mode === 0) {
        return ['on', 'Works with DezKVM', 'There is nothing to do. In mode 0 the computer also sees a custom device that DezKVM does not use. ' +
            'Mode 2 is recommended for Mac, Linux and Android: set the chip up again if keyboard or mouse cause trouble there.'];
    }
    if (s.right) return ['on', 'Set up for DezKVM', 'There is nothing to do.'];
    if (s.stored_baud === 9600 && s.mode === 0) return ['warn', 'Factory settings', 'Keyboard and mouse react slowly at 9600 baud. Set it up for DezKVM.'];
    return ['warn', 'Not set up for DezKVM', (s.stored_baud === 115200 ? 'In mode ' + s.mode + ' the computer does not get both a keyboard and a mouse.' :
        'A port unit needs 115200 baud.') + ' Set it up for DezKVM.'];
}

// The stored bytes, with those marked that are different from before
function byteLine(name, settings, before) {
    const old = before ? before.split(' ') : null;
    return h('div', null, h('small', null, name), h('code', null, settings.split(' ').flatMap((byte, i) =>
        [old && old[i] !== byte ? h('mark', null, byte) : byte, ' '])));
}

function newChipView(work) {
    const dot = h('span', { class: 'status-dot' }), headline = h('b'), advice = h('small');
    const list = Object.fromEntries(Object.entries({ baud: 'Answers at', stored: 'Stored speed', mode: 'Stored mode', name: 'Name on the computer', id: 'USB ID', computer: 'Computer', version: 'Chip version' })
        .map(([id, name]) => [id, fact(name)]));
    const table = facts(Object.values(list)), bytes = h('div', { class: 'dv-bytes' });
    const change = [button('Set up for DezKVM', () => work('setup'), 'primary'), button('Reset to factory settings', () => work('reset'), 'danger')];
    const title = h('h3');
    const el = h('div', { class: 'st-part', hidden: true }, title, h('div', { class: 'row', role: 'status' }, dot, h('div', { class: 'row-text' }, headline, advice)),
        table, bytes, h('div', { class: 'v-buttons' }, change, button('Check again', () => work('read'))));
    return {
        el,
        busy(name, text) {
            setText(title, name);
            dot.className = 'status-dot busy';
            setText(headline, text);
            setText(advice, 'Leave both USB cables plugged in.');
            for (const b of el.querySelectorAll('button')) b.disabled = true;
            show(el, true);
        },
        draw(name, { now, before }) {
            const [colour, head, text] = verdict(now), answers = !!now.baud;
            setText(title, name);
            dot.className = 'status-dot ' + colour;
            setText(headline, head);
            setText(advice, text);
            show(table, answers);
            show(bytes, answers);
            for (const b of el.querySelectorAll('button')) b.disabled = false;
            for (const b of change) b.disabled = !answers;
            if (!answers) return;
            list.baud.set(now.baud + ' baud');
            list.stored.set(now.stored_baud + ' baud');
            list.mode.set(now.mode + ', ' + (MODES[now.mode] || 'unknown'));
            list.name.set([now.manufacturer, now.product].filter(Boolean).join(' '));
            list.id.set(now.usb_id);
            list.computer.set(now.computer ? 'Uses it as keyboard and mouse' : 'Does not use it');
            list.version.set(now.version);
            bytes.replaceChildren(...[before && before.settings && byteLine('Stored before', before.settings), byteLine(before ? 'Stored now' : 'Stored bytes', now.settings, before && before.settings)].filter(Boolean));
        },
        failed(message) {
            dot.className = 'status-dot bad';
            setText(headline, 'That did not work');
            setText(advice, message);
            show(table, false);
            show(bytes, false);
            for (const b of el.querySelectorAll('button')) b.disabled = change.includes(b);
        },
        hide() { show(el, false); }
    };
}

/* --------------------------------------------------- the reset by hand */

const figure = (src, alt, ...caption) => h('figure', { class: 'dv-figure' }, h('img', { src, alt, loading: 'lazy' }), h('figcaption', null, caption));
const outside = (href, text) => h('a', { href, target: '_blank', rel: 'noopener noreferrer' }, text);

function newHandReset() {
    const steps = h('div', { class: 'dv-hand', hidden: true },
        h('ol', null,
            h('li', null, 'Unplug everything from the port unit and open its case. Touch something metal that is earthed, so that you carry no static charge.'),
            h('li', null, 'Find the chip marked CH9329, it has 16 pins. The dot shows pin 1. Count against the clock from there: ', h('b', null, 'pin 10 is DEF'), ' and ', h('b', null, 'pin 14 is GND'), '.'),
            h('li', null, 'Plug in only the USB cable to the computer. The chip gets its power from there.'),
            h('li', null, 'Connect DEF to GND with a thin wire for ', h('b', null, 'more than 3 seconds'), '. Every other GND works as well and is easier to hit, for example a pad marked GND. ' +
                'Pins 15 and 16 right beside pin 14 carry power: a short there can destroy the chip.'),
            h('li', null, 'Take the wire away, then unplug the cable and wait a few seconds.'),
            h('li', null, 'Close the case, plug in both USB cables and check the chip above. It answers at 9600 baud now. Set it up for DezKVM.')),
        figure('/img/ch9329-pins.svg', 'The CH9329 from above: pin 10, DEF, is the second from the right in the upper row, pin 14, GND, the third from the left. VCC and V33 are left of GND.',
            'The chip from above, with pin 1 at the bottom left. On your board it may be turned.'),
        figure('/img/ch9329-example.jpg', 'Photo of a circuit board with DEF and GND marked',
            'An example, the DezKVM-Go PCB Rev2. Other boards look different, go by the pins of the chip. These instructions and the photo are from ',
            outside(RESETTER, 'dezkvm-go-resetter'), ' (GPL-3.0).'));
    const open = button('Show the reset by hand', async () => {
        const sure = await askTwice({
            title: 'Reset a chip by hand?',
            text: [
                'You open the port unit and touch its circuit board while it has power.',
                'A wire at the wrong place can destroy the port unit, the USB port of the computer or this host.',
                'Do this only if you are used to working on electronics, and only if the chip does not answer any more.'
            ]
        }, {
            title: 'Really open the port unit?', action: 'Show me how',
            text: 'Nobody but you is responsible for what happens to the hardware. If you are not sure, stop here and ask somebody who does this often.'
        });
        if (!sure) return;
        show(steps, true);
        show(open, false);
    }, 'danger');
    return part('The chip does not answer any more', h('p', { class: 'v-note' }, 'Then only its DEF pin brings back the factory settings, with a wire on the open circuit board. Try the reset above first.'), open, steps);
}

/* ------------------------------------------------------------ the tool */

export function newDeveloperTools() {
    const chips = newList('No serial adapter found. The keyboard chip of a port unit is behind one: plug the unit into this host.');
    const view = newChipView(work);
    const machine = newMachineDefaults();
    const tools = h('div', { hidden: true }, machine.el,
        part('Keyboard chips', h('p', { class: 'v-note' }, 'The CH9329 in a port unit is the keyboard and the mouse of the computer. A new one runs at 9600 baud and has to be set up once for DezKVM. ' +
            'Checking it interrupts keyboard and mouse of its port for a few seconds.'), chips.el, button('Look again', () => load().catch(toastError), 'small')),
        view.el, newHandReset(), newFactoryReset());
    const warning = newWarning(() => { accepted = true; enter(); loadAll().catch(toastError); });
    let list = [], chosen = null, working = false, seen = '';

    function enter() {
        show(warning, !accepted);
        show(tools, accepted);
    }

    const portOf = chip => ports.find(chip.port);
    const nameOf = chip => chip.port ? (portOf(chip) || { name: chip.port }).name : 'Serial adapter at USB ' + chip.path;

    // Tells who would lose keyboard and mouse
    function users(chip) {
        const names = [...new Set((portOf(chip) || { people: [] }).people.map(p => p.name))];
        return names.length ? names.join(' and ') + (names.length > 1 ? ' have' : ' has') + ' this port open right now.' : '';
    }

    function draw() {
        chips.draw(list.map(chip => row(icon('chip', 18), nameOf(chip),
            [chip.device, 'USB ' + chip.path, !chip.port && 'not part of a port unit'].filter(Boolean).join(' · '),
            h('button', { class: 'v-btn small', type: 'button', disabled: working, onclick: () => choose(chip) }, 'Check'))));
    }

    async function load() {
        if (!accepted) return;
        seen = plugged();
        list = await api('GET', '/api/v1/developer/chips');
        if (chosen && !working && !list.some(chip => chip.path === chosen.path)) { chosen = null; view.hide(); }
        draw();
    }

    const loadAll = () => Promise.all([load(), accepted && machine.load()]);

    async function choose(chip) {
        if (!chip.port && !await confirmBox({
            title: 'Is this your port unit?', action: 'Check it',
            text: 'DezKVM does not know what is behind ' + chip.device + '. If it is something else, like a UPS or a smart home stick, it may react to the question in an unexpected way.'
        })) return;
        chosen = chip;
        work('read');
    }

    async function allowed(action) {
        const name = nameOf(chosen);
        if (action === 'setup') {
            return confirmBox({
                title: 'Set up the chip of “' + name + '”?', action: 'Set up', danger: true,
                text: points([
                    'Stores 115200 baud, mode 2 (keyboard and mouse) and the USB names “imuslab” and “DezKVM” in the chip.',
                    'Keyboard and mouse of this port stop for about 10 seconds. Leave both USB cables plugged in until it is done.',
                    users(chosen)
                ])
            });
        }
        return action !== 'reset' || askTwice({
            title: 'Reset the chip of “' + name + '”?',
            text: [
                'The chip goes back to 9600 baud and forgets its USB names. The port does not work properly until the chip is set up again.',
                'If this is interrupted, the chip may not answer any more. Then only the reset by hand is left, on the open circuit board.',
                users(chosen)
            ]
        }, {
            title: 'Really erase the settings of this chip?', action: 'Reset the chip',
            text: 'This resets the keyboard chip of “' + name + '” now. Leave both USB cables plugged in until it is done.'
        });
    }

    const DOING = { read: 'Checking the chip…', setup: 'Setting up the chip…', reset: 'Resetting the chip…' };
    async function work(action) {
        if (working || !await allowed(action)) return;
        const chip = chosen;
        working = true;
        view.busy(nameOf(chip), DOING[action]);
        draw();
        view.el.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
        try {
            view.draw(nameOf(chip), await api('POST', '/api/v1/developer/chips/' + encodeURIComponent(chip.path) + '/' + action,
                action === 'reset' ? { confirm: RESET_WORD } : undefined));
        } catch (err) { view.failed(err.message); }
        working = false;
        load().catch(toastError);
    }

    // The list only changes when something is plugged in or renamed
    const plugged = () => ports.all.map(p => p.uuid + p.usb_kvm_device + p.name).join();

    enter();
    return { content: [warning, tools], load: loadAll, draw() { if (accepted && plugged() !== seen) load().catch(toastError); } };
}
