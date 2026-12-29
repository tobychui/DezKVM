/*
    systems.js — finds out from the name of an image what it installs, and
    draws the logo of that

        describeImage('debian-12.5.0-amd64-netinst.iso')
        -> { system: 'debian', title: 'Debian 12.5.0', tags: ['Network install', 'x86-64'] }

    A name that is not known gets the file name as title and a plain disc, or
    the logo of Windows if the host found that in the image.
*/
import { h } from './util.js';
import { icon } from './icons.js';

// Colour of the tile, then what is on it: a character of the brand font, a
// path drawn with lines ('line:') or filled ('fill:'), or letters
const SWIRL = 'M7.37 9.35L6.89 9.35L6.42 9.15L6.01 8.81L5.68 8.34L5.47 7.76L5.42 7.12L5.53 6.44L5.82 5.79L6.28 5.2L6.9 4.71L7.64 4.38L8.47 4.23L9.35 4.29L10.21 4.56L11.02 5.04L11.7 5.72L12.22 6.57L12.54 7.54L12.62 8.58L12.44 9.64L12.02 10.65L11.36 11.56L10.48 12.3L9.43 12.83L8.27 13.1L7.06 13.1L5.85 12.8L4.73 12.23L3.76 11.4L3 10.35L2.49 9.13L2.27 7.81L2.37 6.46L2.79 5.15L3.51 3.96L4.49 2.95L5.7 2.19L7.06 1.72L8.51 1.59L9.96 1.79L11.34 2.33L12.57 3.18L13.57 4.31L14.32 5.63L14.09 5.71L13.34 4.46L12.3 3.46L11.1 2.74L9.8 2.32L8.47 2.21L7.17 2.41L5.99 2.89L4.97 3.61L4.17 4.53L3.62 5.58L3.32 6.7L3.3 7.83L3.53 8.9L3.99 9.87L4.64 10.69L5.45 11.31L6.35 11.73L7.29 11.91L8.23 11.88L9.11 11.63L9.89 11.21L10.53 10.63L11 9.94L11.29 9.18L11.39 8.4L11.32 7.64L11.07 6.94L10.69 6.33L10.19 5.85L9.61 5.51L8.99 5.32L8.37 5.29L7.77 5.39L7.24 5.62L6.79 5.96L6.46 6.38L6.24 6.84L6.14 7.33L6.16 7.8L6.29 8.23L6.51 8.59L6.79 8.87L7.13 9.06L7.48 9.13z';
const FLAKE = 'M8 8L14 8M11.4 8L12.7 10.25M8 8L11 13.2M9.7 10.94L8.4 13.2M8 8L5 13.2M6.3 10.94L3.7 10.94M8 8L2 8M4.6 8L3.3 5.75M8 8L5 2.8M6.3 5.06L7.6 2.8M8 8L11 2.8M9.7 5.06L12.3 5.06';
const PEAKS = 'M1.8 12.5L6.2 5l3 5 M7.8 7.8L10 4.2l4.4 8.3';
const WRENCH = 'M13.3 4.6a3.6 3.6 0 0 1-4.9 4.3L4.6 12.7a1.4 1.4 0 0 1-2-2l3.8-3.8a3.6 3.6 0 0 1 4.3-4.9L8.6 4.2l.4 2 2 .4z';
const WAVES = 'M3 9.8a7 7 0 0 1 10 0 M5.3 12a3.8 3.8 0 0 1 5.4 0 M1 7.3a10 10 0 0 1 14 0';
const LOGOS = {
    ubuntu: ['#e95420', '\uf7df'], windows: ['#0a76d0', '\uf17a'], linux: ['#4a5361', '\uf17c'], redhat: ['#d9000d', '\uf7bc'],
    fedora: ['#3c6eb4', '\uf798'], suse: ['#5da023', '\uf7d6'], centos: ['#7a2f86', '\uf789'], freebsd: ['#ab2b28', '\uf3a4'],
    apple: ['#5b6069', '\uf179'], android: ['#2f9e5b', '\uf17b'], raspberry: ['#c51a4a', '\uf7bb'],
    debian: ['#c4214f', 'fill:' + SWIRL], arch: ['#1488c6', 'line:M8 2.2L2.6 13.6c1.6-1 2.9-1.6 4-1.9.1-1.8.6-2.9 1.4-2.9s1.3 1.1 1.4 2.9c1.1.3 2.4.9 4 1.9z'],
    alpine: ['#0d597f', 'line:' + PEAKS], proxmox: ['#e57000', 'line:M3 3.5l4.2 4.5L3 12.5 M13 3.5L8.8 8l4.2 4.5'],
    nixos: ['#5277c3', 'line:' + FLAKE], manjaro: ['#2aa584', 'fill:M2.5 2.5h7v3h-4v8h-3z M6.5 6.5h3v7h-3z M10.5 2.5h3v11h-3z'],
    rocky: ['#0e9f6e', 'line:M2.6 10.6a6 6 0 1 1 10.8 0 M4.4 13L9.3 7.9l3.4 3.5'], mint: ['#5b9e35', 'line:M2.5 4v5.2a3 3 0 0 0 3 3h5a3 3 0 0 0 3-3V7a1.8 1.8 0 0 0-3.6 0v2.2 M9.9 7a1.8 1.8 0 0 0-3.6 0v2.2'],
    truenas: ['#0095d5', 'line:M8 2.5l5.5 3L8 8.5l-5.5-3z M2.5 8.2l5.5 3 5.5-3 M2.5 10.8l5.5 3 5.5-3'], openwrt: ['#0099c4', 'line:' + WAVES],
    homeassistant: ['#1298cf', 'line:M2.3 8.3L8 2.6l5.7 5.7 M3.8 7.2v6h8.4v-6 M8 13V8.5 M8 11l2.2-2 M8 9.8L6 8'],
    unraid: ['#ea5b1f', 'line:M2.5 6.5v3 M4.7 4.5v7 M6.9 6v4 M9.1 6v4 M11.3 4.5v7 M13.5 6.5v3'],
    alma: ['#17324d', 'Al'], oracle: ['#c74634', 'OL'], kali: ['#2b6be0', 'K'], pop: ['#3a9fae', 'P!'], zorin: ['#1391d6', 'Z'], elementary: ['#4a90d9', 'e'],
    endeavour: ['#6f3fb0', 'E'], gentoo: ['#54487a', 'g'], pfsense: ['#1f3b7a', 'pf'], opnsense: ['#d94f00', 'OP'], vmware: ['#607078', 'vm'], xcp: ['#cc3f3f', 'xcp'],
    omv: ['#4b8fc9', 'OMV'], bsd: ['#b0892a', 'BSD'], armbian: ['#b8361f', 'A'],
    tool: ['#76808f', 'line:' + WRENCH], other: ['#8a93a1', '']
};

// Pattern in the file name, logo, name. The first one that fits counts.
const KNOWN = [
    [/kubuntu/, 'ubuntu', 'Kubuntu'], [/xubuntu/, 'ubuntu', 'Xubuntu'], [/lubuntu/, 'ubuntu', 'Lubuntu'], [/ubuntu/, 'ubuntu', 'Ubuntu'],
    [/raspios|raspbian|raspberry/, 'raspberry', 'Raspberry Pi OS'], [/armbian/, 'armbian', 'Armbian'], [/debian/, 'debian', 'Debian'],
    [/linux ?mint|\blmde/, 'mint', 'Linux Mint'], [/\bpop.?os/, 'pop', 'Pop!_OS'], [/zorin/, 'zorin', 'Zorin OS'], [/elementary ?os/, 'elementary', 'elementary OS'],
    [/kali/, 'kali', 'Kali Linux'], [/endeavouros/, 'endeavour', 'EndeavourOS'], [/manjaro/, 'manjaro', 'Manjaro'], [/arch ?linux/, 'arch', 'Arch Linux'],
    [/proxmox ve/, 'proxmox', 'Proxmox VE'], [/proxmox backup server/, 'proxmox', 'Proxmox Backup Server'], [/proxmox mail gateway/, 'proxmox', 'Proxmox Mail Gateway'], [/proxmox/, 'proxmox', 'Proxmox'],
    [/truenas scale/, 'truenas', 'TrueNAS SCALE'], [/truenas core/, 'truenas', 'TrueNAS CORE'], [/truenas/, 'truenas', 'TrueNAS'], [/freenas/, 'truenas', 'FreeNAS'],
    [/openmediavault|\bomv/, 'omv', 'openmediavault'], [/unraid/, 'unraid', 'Unraid'], [/pfsense/, 'pfsense', 'pfSense'], [/opnsense/, 'opnsense', 'OPNsense'], [/openwrt/, 'openwrt', 'OpenWrt'],
    [/\bhaos|home ?assistant/, 'homeassistant', 'Home Assistant OS'], [/vmvisor|esxi/, 'vmware', 'VMware ESXi'], [/xcp ng/, 'xcp', 'XCP-ng'],
    [/alpine/, 'alpine', 'Alpine Linux'], [/nixos/, 'nixos', 'NixOS'], [/gentoo/, 'gentoo', 'Gentoo'], [/slackware(64)?/, 'linux', 'Slackware'], [/\bvoid live/, 'linux', 'Void Linux'],
    [/fedora/, 'fedora', 'Fedora'], [/centos stream/, 'centos', 'CentOS Stream'], [/centos/, 'centos', 'CentOS'], [/rocky/, 'rocky', 'Rocky Linux'], [/almalinux/, 'alma', 'AlmaLinux'],
    [/\brhel|red ?hat/, 'redhat', 'Red Hat Enterprise Linux'], [/oracle ?linux( r)?/, 'oracle', 'Oracle Linux'],
    [/opensuse leap/, 'suse', 'openSUSE Leap'], [/opensuse tumbleweed/, 'suse', 'openSUSE Tumbleweed'], [/opensuse/, 'suse', 'openSUSE'], [/\bsles?\b|suse/, 'suse', 'SUSE Linux Enterprise'],
    [/freebsd/, 'freebsd', 'FreeBSD'], [/openbsd/, 'bsd', 'OpenBSD'], [/netbsd/, 'bsd', 'NetBSD'],
    [/mac ?os|os ?x\b/, 'apple', 'macOS'], [/android/, 'android', 'Android'],
    [/memtest(86)?\+?/, 'tool', 'Memtest86'], [/clonezilla/, 'tool', 'Clonezilla'], [/gparted/, 'tool', 'GParted'], [/systemrescue(cd)?/, 'tool', 'SystemRescue'], [/rescuezilla/, 'tool', 'Rescuezilla'],
    [/hbcd|hiren/, 'tool', 'Hiren’s BootCD'], [/ventoy/, 'tool', 'Ventoy'], [/netboot\.xyz/, 'tool', 'netboot.xyz'], [/shredos/, 'tool', 'ShredOS'],
    [/virtio win/, 'windows', 'VirtIO drivers for Windows'], [/win(dows)? ?server|server eval/, 'windows', 'Windows Server'],
    [/win(dows)? ?(?=(xp|vista|7|8|10|11)\b)|windows|\btiny(?=1[01]\b)/, 'windows', 'Windows'],
    [/linux/, 'linux', 'Linux']
];
const PROCESSORS = [[/\b(x86.64|amd64|x64(v\d)?|x64fre|64 ?bit)\b/, 'x86-64'], [/\b(aarch64|arm64)\b/, 'ARM64'], [/\b(armhf|armv7l?|armv6)\b/, 'ARM'], [/\b(i[3-6]86|x86|32 ?bit)\b/, '32-bit']];
const KINDS = [[/netinst|net ?install|netboot(?!\.xyz)/, 'Network install'], [/server/, 'Server'], [/desktop|workstation/, 'Desktop'], [/minimal|\bmini\b/, 'Minimal'], [/\blive/, 'Live'],
    [/gnome/, 'GNOME'], [/\bkde|plasma/, 'KDE'], [/xfce/, 'Xfce'], [/cinnamon/, 'Cinnamon'], [/\bmate\b/, 'MATE']];
const MAX_KINDS = 2;

export function describeImage(file, kind = '') {
    const words = file.replace(/\.(iso|img)$/i, '').toLowerCase().replace(/[-_ ]+/g, ' ');
    const processor = PROCESSORS.find(([pattern]) => pattern.test(words));
    const found = KNOWN.find(([pattern]) => pattern.test(words));
    if (!found) return { system: /windows/.test(kind) ? 'windows' : 'other', title: file, tags: processor ? [processor[1]] : [] };
    const [pattern, system, name] = found;

    // The version is the first number behind the name, or else before it
    let rest = words;
    for (const [p] of PROCESSORS) rest = rest.replace(p, ' ');
    const at = rest.match(pattern) || { index: 0, 0: '' };
    const before = rest.slice(0, at.index), after = rest.slice(at.index + at[0].length);
    const number = text => (text.match(/\b\d{4} \d\d \d\d\b/) || text.match(/(?<![a-z\d.])\d+(\.\d+)*(u\d+[a-z]?)?(?![\d])/) || [''])[0].replace(/ /g, '-').replace('u', 'U');
    let version = system === 'windows' ? (after.match(/^ ?(xp|vista|\d+(\.\d+)*)\b/) || [''])[0].trim() : number(after) || number(before);
    if (system === 'windows') version = [version.replace('xp', 'XP').replace('vista', 'Vista'), (after.match(/\b\dd?\dh\d\b/) || [''])[0].toUpperCase()].filter(Boolean).join(' ');

    let kinds = KINDS.filter(([p, kind]) => p.test(words) && !name.includes(kind)).map(([, kind]) => kind);
    if (kinds.some(kind => kind === 'Server' || kind === 'Desktop')) kinds = kinds.filter(kind => kind !== 'Live');
    return { system, title: [name, version].filter(Boolean).join(' '), tags: [...kinds.slice(0, MAX_KINDS), processor && processor[1]].filter(Boolean) };
}

const SVG = 'http://www.w3.org/2000/svg';

// The logo on a tile
export function systemLogo(system) {
    const [color, mark] = LOGOS[system] || LOGOS.other;
    const tile = h('span', { class: 'sys', style: 'background:' + color, 'aria-hidden': 'true' });
    const path = mark.match(/^(line|fill):(.*)$/);
    if (path) {
        const svg = document.createElementNS(SVG, 'svg'), shape = document.createElementNS(SVG, 'path');
        svg.setAttribute('viewBox', '0 0 16 16');
        svg.setAttribute('class', path[1]);
        shape.setAttribute('d', path[2]);
        svg.append(shape);
        tile.append(svg);
    } else if (!mark) tile.append(icon('disc', 24));
    else if (mark > '\ue000') tile.append(h('i', null, mark));
    else tile.append(h('b', { class: mark.length > 2 ? 'long' : '' }, mark));
    return tile;
}
export const knownSystems = Object.keys(LOGOS);
