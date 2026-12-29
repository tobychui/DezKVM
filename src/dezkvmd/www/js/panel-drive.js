/*
    panel-drive.js — the drive panel: where the USB drive is connected, its
    files, images and formatting

    The file list is a page of its own in a frame. It hands over the files that
    are dropped on it. Uploads (file-uploads.js), copies and image writes
    (jobs.js) go on when the panel closes, their cards are in corner.js.
*/
import { h, api, setText, show, toast, toastError, formatBytes, confirmBox, copyText, APIError } from './util.js';
import { icon } from './icons.js';
import { account, ports, portWorks } from './ports.js';
import { withKVM, withComputer, switchDrive, ejected, RECEIVING } from './drives.js';
import { jobs } from './jobs.js';
import { onFileArrived, uploadFiles } from './file-uploads.js';
import { newLibrary } from './library.js';

const MAX_PARTITIONS = 4;
const MIB = 1024 * 1024;
const REFRESH_MS = 800; // many small files can arrive in a second
const UNITS = { MB: 1, GB: 1024, TB: 1024 * 1024 }; // in MiB, as the server counts
const FILE_SYSTEMS = { exfat: 'exFAT (recommended)', fat32: 'FAT32 (files up to 4 GB)', ntfs: 'NTFS (Windows)', ext4: 'ext4 (Linux)' };

// It is here and works, but someone unmounted it
const unmounted = port => withKVM(port) && !!port.storage_device && !port.storage_browsable && !port.drive_job &&
    !!port.parts.drive && !port.parts.drive.reason;

const sentence = text => text[0].toUpperCase() + text.slice(1) + '.';

/* ------------------------------------------------------------ overview */

function driveTab(viewer) {
    const { uuid } = viewer.session;
    let switching = false;
    const choose = side => async () => {
        const port = viewer.session.port;
        if (switching || (side === 'kvm' ? withKVM(port) : withComputer(port))) return;
        if (side === 'kvm' && !await ejected(port)) return;
        switching = true;
        update();
        try {
            await switchDrive(uuid, side);
            toast(side === 'kvm' ? 'The KVM has the USB drive' : 'The remote computer has the USB drive');
        } catch (err) { toastError(err); }
        switching = false;
        viewer.update();
        loadVolume();
    };
    const kvm = h('button', { onclick: choose('kvm') }, icon('host'), 'This KVM');
    const computer = h('button', { onclick: choose('remote') }, icon('screen'), 'Computer');
    const hint = h('p', { class: 'v-note' });

    const model = h('b'), system = h('span', { class: 'v-tag' });
    const bar = h('div', { class: 'v-usage' });
    const legend = h('div', { class: 'v-legend' });
    const facts = h('dl');
    const unmount = h('button', { class: 'v-btn', onclick: async () => {
        if (!await confirmBox({ title: 'Unmount the USB drive?', action: 'Unmount',
            text: 'The last data is written to the drive. Its files cannot be opened here until it is mounted again.' })) return;
        run(unmount, () => api('POST', '/api/v1/storage/' + uuid + '/unmount'), 'The USB drive is unmounted, it can be taken out now');
    } }, icon('eject', 14), 'Unmount');
    const mount = h('button', { class: 'v-btn', onclick: () => run(mount, () => switchDrive(uuid, 'kvm'), 'The USB drive is mounted') },
        icon('drive', 14), 'Mount');
    const info = h('section', { hidden: true }, h('div', { class: 'v-section-head' }, model, system), bar, legend, facts,
        h('div', { class: 'v-buttons even v-after' }, unmount, mount));

    async function run(button, action, done) {
        button.disabled = true;
        try { await action(); toast(done); } catch (err) { toastError(err); }
        button.disabled = false;
        viewer.update();
    }

    let volume = null, volumeFor = ''; // what the drive holds, and which drive that was
    async function loadVolume() {
        const port = viewer.session && viewer.session.port;
        if (!port) return;
        const key = withKVM(port) && port.storage_browsable && !port.drive_job ? port.storage_uuid + port.storage_device : '';
        if (key !== volumeFor) volume = null;
        volumeFor = key;
        if (key) {
            try {
                const v = await api('GET', '/api/v1/storage/' + uuid + '/volume');
                if (key === volumeFor) volume = v;
            } catch { /* the port tells why */ }
        }
        if (viewer.session) showInfo(viewer.session.port);
    }

    function showInfo(port) {
        show(info, withKVM(port) && !!port.storage_device);
        setText(model, (volume && volume.disk_model) || 'USB drive');
        setText(system, (volume && volume.fs_type) || '');
        show(system, !!system.textContent);
        show(bar, !!volume);
        show(legend, !!volume);
        const list = [];
        if (volume) {
            const c = volume.categories || {}, total = volume.total_bytes || 1;
            const kinds = [['Programs', 'a', c.binary_bytes || 0], ['Media', 'b', c.media_bytes || 0], ['Documents', 'c', c.text_bytes || 0]];
            kinds.push(['Other', 'd', Math.max(0, volume.used_bytes - kinds.reduce((sum, k) => sum + k[2], 0))]);
            bar.replaceChildren(...kinds.map(([, color, bytes]) => h('span', { class: color, style: 'width:' + bytes / total * 100 + '%' })));
            legend.replaceChildren(...kinds.map(([name, color, bytes]) => h('span', null, h('i', { class: 'v-key-' + color }), name + ' ' + formatBytes(bytes))));
            list.push(['Capacity', formatBytes(volume.total_bytes)], ['Used', formatBytes(volume.used_bytes) + ' (' + Math.round(volume.used_bytes / total * 100) + '%)'],
                ['Free', formatBytes(volume.free_bytes)]);
        }
        list.push(['Device', port.storage_device], ['Drive ID', port.storage_uuid]);
        facts.replaceChildren(...list.filter(([, value]) => value).map(([name, value]) => h('div', { class: 'v-fact' }, h('dt', null, name), h('dd', null, value))));
        show(unmount, port.storage_browsable);
        show(mount, unmounted(port));
        unmount.disabled = mount.disabled = !!port.drive_job || !!port.receiving;
    }

    const el = h('div', { class: 'v-stack' },
        h('div', { class: 'v-switch', role: 'group', 'aria-label': 'The USB drive is connected to' }, kvm, computer), hint, info);
    function update() {
        const port = viewer.session.port;
        if (!port) return;
        const works = portWorks(port, 'power') && !!port.parts.drive;
        kvm.setAttribute('aria-pressed', String(withKVM(port)));
        computer.setAttribute('aria-pressed', String(withComputer(port)));
        kvm.disabled = computer.disabled = switching || !works || !!port.drive_job || !!port.receiving;
        let text;
        if (!port.parts.drive) text = 'This port unit has no USB drive.';
        else if (port.drive_job) text = 'Busy: ' + port.drive_job + '.';
        else if (switching) text = 'Switching…';
        else if (port.receiving) text = RECEIVING;
        else if (withComputer(port)) text = 'The remote computer sees the drive like a USB stick that was plugged in.';
        else if (port.storage_browsable) text = 'The drive is here, so files can be copied to it.';
        else if (unmounted(port)) text = 'The drive is unmounted. It can be taken out or switched.';
        else text = sentence(port.parts.drive.reason || 'the drive is not ready');
        setText(hint, text);
        const want = withKVM(port) && port.storage_browsable && !port.drive_job ? port.storage_uuid + port.storage_device : '';
        if (want !== volumeFor) loadVolume(); else showInfo(port);
    }
    return { name: 'Drive', el, update, opened: loadVolume };
}

/* ------------------------------------------------------ pages in frames */

// The remote computer has the drive: offers to take it back
function needsDrive(viewer, text) {
    if (!account.may('files', viewer.session.uuid)) return h('div', null, h('p', { class: 'v-note' }, text + ' You may not switch it yourself.'));
    const take = h('button', { class: 'v-btn primary', onclick: async () => {
        if (!await ejected(viewer.session.port)) return;
        take.disabled = true;
        try { await switchDrive(viewer.session.uuid, 'kvm'); } catch (err) { toastError(err); }
        take.disabled = false;
    } }, 'Connect it to the KVM');
    return h('div', { class: 'v-stack' }, h('p', { class: 'v-note' }, text), take);
}

function filesTab(viewer) {
    const el = h('div', { class: 'v-frame-page' });
    return {
        name: 'Files', el, size: 'wide', update() {},
        opened() {
            if (this.frame) return;
            this.frame = h('iframe', { src: '/tools/file-transfer.html?uuid=' + encodeURIComponent(viewer.session.uuid), title: 'Files', allowfullscreen: '' });
            el.append(this.frame);
        }
    };
}

/* -------------------------------------------------------------- images */

function imagesTab(viewer) {
    const el = h('div', { class: 'v-images' });
    const library = newLibrary(viewer.session.uuid, el);
    el.append(library.el, h('footer', null, h('button', { class: 'v-btn', title: 'Without keeping it in the library', onclick: library.writeFile }, 'Write a local file'),
        h('button', { class: 'v-btn primary', onclick: library.choose }, icon('upload', 14), 'Add images')));
    return { name: 'Images', el, size: 'wide', update() {}, setVisible: library.setVisible, close: () => library.close() };
}

/* -------------------------------------------------------------- format */

const COLORS = 'abcd';
const SYSTEM_NAMES = { vfat: 'FAT32', fat32: 'FAT32', exfat: 'exFAT', ntfs: 'NTFS' };
const LABEL_LENGTH = { fat32: 11, exfat: 15, ext4: 16, ntfs: 32 };
const typed = line => line.fields.size.value.trim() !== '' || line.fields.size.validity.badInput;

// A drive as a row of boxes, each as long as its partition is large. The
// partitions are { name, size in bytes, system }. onclick gets the number of
// the box, or -1 for the unused space.
function diskBar(total, partitions, onclick) {
    const box = (color, name, size, detail, n) => h(onclick ? 'button' : 'div', {
        class: 'v-part ' + color, style: 'flex-grow:' + Math.max(1, size / total * 1000),
        title: name + ', ' + formatBytes(size) + (detail ? ', ' + detail : ''), onclick: onclick && (() => onclick(n))
    }, h('b', null, name), h('span', null, formatBytes(size)), h('span', null, detail));
    const boxes = partitions.map((p, i) => box(COLORS[i % 4], p.name, p.size, p.system, i));
    const free = total - partitions.reduce((sum, p) => sum + p.size, 0);
    if (free > Math.max(8 * MIB, total / 500)) boxes.push(box('free', 'Unused', free, '', -1));
    return h('div', { class: 'v-disk' }, boxes);
}

// The partitions as the server lists them
const planBar = (total, list) => diskBar(total, list.map((p, i) => ({
    name: p.label || 'Partition ' + (i + 1), size: p.size_b, system: SYSTEM_NAMES[p.fstype.toLowerCase()] || p.fstype || 'Unknown'
})));

function formatTab(viewer, panel) {
    const url = '/api/v1/storage/' + viewer.session.uuid + '/format';
    const model = h('b'), size = h('span', { class: 'v-tag' });
    const now = h('div'), layout = h('div');
    const rows = h('div', { class: 'v-stack' });
    const table = h('select', null, h('option', { value: '' }, 'Automatic'), h('option', { value: 'msdos' }, 'MBR'), h('option', { value: 'gpt' }, 'GPT'));
    const add = h('button', { class: 'v-btn', onclick: () => addPartition() }, icon('plus', 14), 'Partition');
    const next = h('button', { class: 'v-btn primary', onclick: preview }, 'Continue');
    const error = h('div', { class: 'mt-error', role: 'alert' });
    const form = h('div', { class: 'v-stack' },
        h('div', { class: 'v-section-head' }, model, size),
        h('p', { class: 'v-quiet' }, 'On the drive now'), now,
        h('p', { class: 'v-quiet' }, 'After formatting'), layout, rows,
        h('div', { class: 'v-row' }, add, h('label', { class: 'v-check' }, 'Partition table', table)),
        error, h('div', { class: 'v-row-end' }, next));
    const result = h('div', { class: 'v-stack', hidden: true });
    const away = needsDrive(viewer, 'The remote computer has the USB drive. To format it, it has to be connected to the KVM.');
    let working = false;
    let disk = null, diskFor = ''; // the answer of the server, and which drive that was

    // Asks for the size of the drive and what is on it
    async function loadDisk(port) {
        const key = withKVM(port) && port.storage_device && !port.drive_job ? port.storage_device + ' ' + port.storage_uuid : '';
        if (key === diskFor) return;
        diskFor = key;
        disk = null;
        draw();
        if (!key) return;
        let answer = null, problem = '';
        try { answer = await api('POST', url + '/preview', { filesystem: 'exfat' }); } catch (err) { problem = err.message; }
        if (key !== diskFor) return;
        disk = answer;
        draw();
        if (problem) error.textContent = problem;
    }

    /* The partitions are the rows of the form */

    function addRow() {
        const size = h('input', { type: 'number', min: 0, step: 'any', 'aria-label': 'Size' });
        const unit = h('select', { 'aria-label': 'Unit' }, Object.keys(UNITS).map(name => h('option', { value: name }, name)));
        const system = h('select', { 'aria-label': 'File system', 'data-part': 'system' }, Object.entries(FILE_SYSTEMS).map(([v, n]) => h('option', { value: v }, n)));
        const label = h('input', { type: 'text', placeholder: 'Name', 'aria-label': 'Name' });
        const line = h('div', { class: 'v-partition' }, h('i'), size, unit, system, label,
            h('button', { class: 'v-icon-btn', title: 'Remove', 'aria-label': 'Remove', onclick: () => { line.remove(); draw(); } }, icon('close', 14)));
        unit.value = 'GB';
        line.fields = { size, unit, system, label };
        line.addEventListener('input', draw);
        line.addEventListener('focusin', mark);
        line.addEventListener('focusout', mark);
        rows.append(line);
        return line;
    }
    // The new partition gets the unused space, or half of the last one
    function addPartition() {
        const last = rows.lastElementChild;
        if (last && !typed(last)) {
            const half = read().parts.at(-1).mb / 2;
            const unit = half >= 2 * UNITS.TB ? 'TB' : half >= 2 * UNITS.GB ? 'GB' : 'MB';
            const value = half / UNITS[unit];
            last.fields.size.value = value >= 10 ? Math.floor(value) : Math.floor(value * 10) / 10;
            last.fields.unit.value = unit;
        }
        const line = addRow();
        draw();
        line.fields.size.focus();
    }
    // The form in MiB. The last partition may be empty and gets what is left.
    function read() {
        const lines = [...rows.children];
        const room = disk ? Math.floor(disk.disk_size_b / MIB) - 1 : 0; // the first one belongs to the partition table
        let left = room, problem = '';
        const parts = lines.map((line, i) => {
            const { size, unit, system, label } = line.fields;
            const rest = !typed(line) && i === lines.length - 1;
            const mb = rest ? Math.max(0, left) : Math.round(Number(size.value) * UNITS[unit.value]);
            left -= mb;
            if (problem) return { mb, rest, system: system.value, label: label.value.trim() };
            if (rest) problem = mb < 1 ? 'There is no space left for partition ' + (i + 1) + '.' : '';
            else if (!typed(line)) problem = 'Partition ' + (i + 1) + ' needs a size. Only the last one can take the rest.';
            else if (!(mb >= 1)) problem = 'The size of partition ' + (i + 1) + ' has to be at least 1 MB.';
            else if (left < 0) problem = 'The partitions do not fit, ' + formatBytes(-left * MIB) + ' are missing.';
            return { mb, rest, system: system.value, label: label.value.trim() };
        });
        return { parts, problem: disk ? problem : '' };
    }
    function draw() {
        const lines = [...rows.children];
        const { parts, problem } = read();
        lines.forEach((line, i) => {
            const { size, system, label } = line.fields;
            line.firstElementChild.className = 'v-swatch ' + COLORS[i];
            size.placeholder = i === lines.length - 1 ? 'The rest' : 'Size';
            label.maxLength = LABEL_LENGTH[system.value];
            line.querySelector('button').style.visibility = lines.length === 1 ? 'hidden' : '';
        });
        error.textContent = problem;
        add.disabled = !disk || lines.length >= MAX_PARTITIONS;
        next.disabled = !disk || !!problem;
        setText(model, disk ? disk.model || 'USB drive' : 'USB drive');
        setText(size, disk ? formatBytes(disk.disk_size_b) : '…');
        if (!disk) { now.replaceChildren(); layout.replaceChildren(); return; }
        now.replaceChildren(planBar(disk.disk_size_b, disk.current || []));
        layout.replaceChildren(diskBar(disk.disk_size_b, parts.map((p, i) => ({
            name: p.label || 'Partition ' + (i + 1), size: Math.max(0, p.mb || 0) * MIB, system: SYSTEM_NAMES[p.system] || p.system
        })), n => {
            if (n >= 0) rows.children[n].fields.size.focus(); else if (!add.disabled) addPartition();
        }));
        mark();
    }
    // Shows which box belongs to the row that is being changed
    function mark() {
        const current = [...rows.children].findIndex(line => line.contains(document.activeElement));
        layout.querySelectorAll('.v-part').forEach((box, i) => box.classList.toggle('active', i === current));
    }

    async function preview() {
        const body = { part_table: table.value, partitions: read().parts.map(p => ({ size_mb: p.rest ? 0 : p.mb, filesystem: p.system, label: p.label })) };
        let plan, problem = '';
        next.disabled = true;
        try { plan = await api('POST', url + '/preview', body); } catch (err) { problem = err.message; }
        draw();
        if (!plan) { error.textContent = problem; return; }
        show(form, false);
        show(result, true);
        result.replaceChildren(
            h('p', null, 'Everything on the drive ', h('code', null, plan.disk), ' (' + formatBytes(plan.disk_size_b) + ') is erased. It gets a new ' +
                (plan.part_table === 'gpt' ? 'GPT' : 'MBR') + ' partition table with:'),
            planBar(plan.disk_size_b, plan.partitions || []),
            h('table', { class: 'v-table' }, h('thead', null, h('tr', null, ['Partition', 'Size', 'File system', 'Name'].map(t => h('th', null, t)))),
                h('tbody', null, (plan.partitions || []).map(p => h('tr', null, [p.name, formatBytes(p.size_b), p.fstype, p.label || '–'].map(t => h('td', null, t)))))),
            h('div', { class: 'v-row-end' }, h('button', { class: 'v-btn', onclick: back }, 'Back'),
                h('button', { class: 'v-btn danger', onclick: () => run(body) }, 'Erase and format')));
    }
    function back() { show(result, false); show(form, true); viewer.update(); }
    async function run(body) {
        working = true;
        result.replaceChildren(h('p', null, 'Formatting… Do not switch the drive or turn off the KVM.'), h('progress'));
        let problem = '';
        try { await api('POST', url, body); } catch (err) { problem = err.message; }
        working = false;
        diskFor = '';
        if (!problem) {
            toast('The drive is formatted', 'success');
            back();
            panel.tellFrames({ type: 'dezkvm-format-complete' });
            return;
        }
        result.replaceChildren(h('p', null, 'Formatting failed:'), h('pre', { class: 'v-paste' }, problem),
            h('div', { class: 'v-row-end' }, h('button', { class: 'v-btn', onclick: () => copyText(problem).then(() => toast('Copied'), toastError) }, 'Copy'),
                h('button', { class: 'v-btn', onclick: back }, 'Back')));
    }
    addRow();
    draw();

    const el = h('div', { class: 'v-stack' }, away, form, result);
    return {
        name: 'Format', el, size: 'medium',
        update() {
            const port = viewer.session.port;
            if (!port || working) return;
            const here = !(port.parts.drive && withComputer(port));
            show(away, !here);
            if (!here) show(result, false);
            show(form, here && result.hidden);
            loadDisk(port);
        }
    };
}

/* --------------------------------------------------------------- panel */

export const drivePanel = {
    title: () => 'USB drive',

    build(viewer) {
        const panel = {
            tellFrames(message) {
                for (const tab of tabs) if (tab.frame && tab.frame.contentWindow) tab.frame.contentWindow.postMessage(message, window.location.origin);
            }
        };
        const tabs = [driveTab(viewer), filesTab(viewer), imagesTab(viewer), formatTab(viewer, panel)];
        ['files', 'files', 'power', 'power'].forEach((need, i) => { tabs[i].need = need; });
        const allowed = tab => account.may(tab.need, viewer.session.uuid);
        let active = tabs[0], shown = false;
        const showImages = () => tabs[2].setVisible(shown && active === tabs[2]);
        const strip = h('div', { class: 'v-tabs', role: 'tablist' }, tabs.map(tab => {
            tab.button = h('button', { role: 'tab', onclick: () => select(tab) }, tab.name);
            return tab.button;
        }));
        const { uuid } = viewer.session;
        const el = h('div', { class: 'v-tabbed' }, strip, tabs.map(tab => tab.el));

        // Copied files show up in the list by themselves
        const unfollow = jobs.onEnd(job => {
            if (!el.isConnected) unfollow();
            else if (job.ports.includes(uuid)) panel.tellFrames({ type: 'dezkvm-files-changed' });
        });
        let refresh = 0;
        const unfollowFiles = onFileArrived(port => {
            if (port !== uuid || refresh) return;
            refresh = setTimeout(() => { refresh = 0; panel.tellFrames({ type: 'dezkvm-files-changed' }); }, REFRESH_MS);
        });

        function select(tab) {
            active = tab;
            tabs.forEach(t => { show(t.el, t === tab); t.button.setAttribute('aria-selected', String(t === tab)); });
            viewer.sizePanel();
            tab.update();
            if (tab.opened) tab.opened();
            showImages();
        }

        // The file list has to know when the drive moves or is unmounted
        let driveState = null;
        function followDrive(port) {
            const state = [port.usb_mass_storage_side, port.storage_browsable, port.storage_uuid, port.state].join(' ');
            if (driveState !== null && state !== driveState) panel.tellFrames({ type: 'dezkvm-storage-side-changed' });
            driveState = state;
        }

        // The file list asks for its drive or that of another port, and has
        // files to upload
        const onMessage = async event => {
            if (event.origin !== window.location.origin || !event.data) return;
            if (!el.isConnected) { window.removeEventListener('message', onMessage); return; }
            if (event.source !== (tabs[1].frame && tabs[1].frame.contentWindow)) return;
            const { type, side, port: other } = event.data;
            if (type === 'dezkvm-upload-files') { uploadFiles(uuid, event.data.folder, event.data.files).catch(toastError); return; }
            if (type !== 'dezkvm-request-storage-side') return;
            const port = other ? ports.find(other) : viewer.session.port;
            if (port && port.receiving && side !== 'kvm') toast(RECEIVING, 'warning', 8000);
            else if (port && (side !== 'kvm' || await ejected(port))) {
                toast(side !== 'kvm' ? 'Switching the USB drive to the remote computer…'
                    : withKVM(port) ? 'Mounting the USB drive…' : 'Switching the USB drive to the KVM…');
                try { await switchDrive(port.uuid, side === 'kvm' ? 'kvm' : 'remote'); } catch (err) { toastError(err instanceof APIError ? err : new Error('The drive was not switched.')); }
            }
            panel.tellFrames({ type: 'dezkvm-storage-side-answered' });
        };
        window.addEventListener('message', onMessage);

        return {
            el,
            size: () => active.size,
            setVisible(on) { shown = on; showImages(); },
            close() {
                tabs[2].close();
                unfollowFiles();
            },
            opened() {
                select(allowed(active) ? active : tabs.find(allowed) || active);
                viewer.corner.atDrive();
            },
            update: () => {
                if (!viewer.session) return;
                if (viewer.session.port) followDrive(viewer.session.port);
                tabs.forEach(tab => show(tab.button, allowed(tab)));
                if (!el.hidden && !allowed(active) && tabs.some(allowed)) select(tabs.find(allowed));
                if (!el.hidden) active.update();
            }
        };
    }
};
