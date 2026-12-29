/*
    permissions.js — a table with a tick for everything that is allowed on a
    port, for agents and for operators. The permissions are those of
    mod/auth/users.go.
*/
import { h } from './util.js';
import { ports } from './ports.js';

const ALL = '*'; // stands for every port, also later ones
const COLUMNS = [
    ['see', 'See', 'Picture, sound and state'],
    ['input', 'Keyboard and mouse', 'Controlling the computer'],
    ['files', 'Files', 'The files on the USB drive, and which side has it'],
    ['power', 'Power and disks', 'Power buttons, and writing over the whole USB drive']
];

// "Office PC: see, keyboard and mouse"
export function permissionText(given) {
    return Object.entries(given || {}).filter(([, list]) => list.length).map(([id, list]) =>
        (id === ALL ? 'All ports' : (ports.find(id) || { name: 'A port that is gone' }).name) + ': ' +
        COLUMNS.filter(([p]) => list.includes(p)).map(([, name]) => name.toLowerCase()).join(', ')).join(' · ');
}

// given maps the ID of a port or '*' to a list of permissions. may(permission,
// port) tells what can be given at all. value() returns the new map.
export function newPermissionTable(given = {}, may = () => true, onchange = () => {}) {
    const now = new Map(Object.entries(given).map(([id, list]) => [id, new Set(list)]));
    const of = id => { if (!now.has(id)) now.set(id, new Set()); return now.get(id); };
    const boxes = [];

    function set(id, permission, on) {
        const list = of(id);
        if (on) { list.add(permission); list.add('see'); } // nothing works without seeing the port
        else if (permission === 'see') list.clear();
        else list.delete(permission);
        draw();
        onchange();
    }
    function draw() {
        for (const { box, id, permission } of boxes) {
            const byAll = id !== ALL && of(ALL).has(permission);
            box.checked = byAll || of(id).has(permission);
            box.disabled = byAll || !may(permission, id);
        }
    }
    const row = (id, name, note) => h('tr', null, h('td', null, name, note && h('small', null, note)),
        COLUMNS.map(([permission, title]) => {
            const box = h('input', { type: 'checkbox', 'aria-label': name + ': ' + title, onchange: () => set(id, permission, box.checked) });
            boxes.push({ box, id, permission });
            return h('td', null, box);
        }));
    const rest = [...now.keys()].filter(id => id !== ALL && !ports.find(id));
    const el = h('table', { class: 'pm-table' },
        h('thead', null, h('tr', null, h('th', null, 'Port'), COLUMNS.map(([, name, title]) => h('th', { title }, name)))),
        h('tbody', null, row(ALL, 'All ports', 'also those that are added later'), ports.all.map(p => row(p.uuid, p.name)),
            rest.map(id => row(id, 'A port that is gone', id))));
    draw();
    return {
        el,
        value: () => Object.fromEntries([...now].filter(([, list]) => list.size).map(([id, list]) => [id, [...list]])),
        uses: permission => [...now.values()].some(list => list.has(permission))
    };
}
