/*
    drives.js — which side has the USB drive of a port, and switching it
*/
import { h, api, confirmBox } from './util.js';
import { DRIVE_WITH_COMPUTER, DRIVE_WITH_KVM } from './ports.js';
import { viewSettings } from './session.js';

export const withKVM = port => port.usb_mass_storage_side === DRIVE_WITH_KVM;
export const withComputer = port => port.usb_mass_storage_side === DRIVE_WITH_COMPUTER;

// Files that are being uploaded hold the drive, the host does not let it go
export const RECEIVING = 'Files are being uploaded to the USB drive. It can be switched when they are complete, or when the uploads are paused.';

export async function switchDrive(uuid, side) { // 'kvm' or 'remote'
    await api('POST', '/api/v1/mass_storage/switch', new URLSearchParams({ uuid, side }));
}

// Taking the drive from the computer is like pulling out a USB stick, what it
// has not written yet is lost. So this asks to eject it there first. False
// means that the drive should stay where it is.
export async function ejected(port) {
    if (!withComputer(port) || !viewSettings.ejectReminder) return true;
    const skip = h('input', { type: 'checkbox' });
    const yes = await confirmBox({ title: 'Eject the drive on the computer first', action: 'Switch to the KVM', text: h('div', { class: 'v-stack' },
        h('p', null, 'On the computer of ' + port.name + ', use “Eject” on Windows or macOS, or unmount the drive on Linux.'),
        h('p', { class: 'v-note' }, 'If it is still in use there, files can be lost and the drive can be damaged.'),
        h('label', { class: 'v-check' }, skip, 'Don’t show this again')) });
    if (yes && skip.checked) viewSettings.ejectReminder = false;
    return yes;
}
