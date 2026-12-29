/*
    magic-key.js — key combinations one key after the other

    The browser and the own system keep some combinations for themselves. The
    magic key, one that the user chose, sends them all the same: press it, then
    the keys one after the other, and press it again. All of them go out
    together then. Any key can be part of it, up to as many as a keyboard
    reports at once.

    Backspace takes the last key out. When none is left, the magic key cancels.
    So Backspace cannot be part of a combination.

    input.js tells which keys are pressed.
*/
const ownPlatform = (navigator.userAgentData && navigator.userAgentData.platform) || navigator.platform || '';
const ownMac = /Mac|iPhone|iPad/.test(ownPlatform), ownWindows = /Win/.test(ownPlatform);

// With the names that they have on the computer in front of the user
const NAMES = {
    ControlRight: 'Right Ctrl', ShiftRight: 'Right Shift', AltRight: ownMac ? 'Right Option' : 'Right Alt',
    MetaRight: ownMac ? 'Right Cmd' : ownWindows ? 'Right Win' : 'Right Super',
    ContextMenu: 'Menu', ScrollLock: 'Scroll Lock', Pause: 'Pause', NumLock: 'Num Lock'
};
export const magicKeyName = code => NAMES[code] || code;

// The keys to choose from. Windows opens its menu with the Win key.
export const magicKeys = chosen => [...Object.keys(NAMES).filter(code => code !== 'MetaRight' || !ownWindows || chosen === code),
    ...Array.from({ length: 12 }, (_, i) => 'F' + (i + 1))];

export class MagicKey {
    // max is the number of keys, sendAll(keys) presses all of them and releases
    // them again, onChange({ magic, names } or null) shows what is
    // collected. magic is the event.code of the magic key.
    constructor({ max, sendAll, onChange }) {
        Object.assign(this, { max, sendAll, onChange });
        this.magic = '';     // while keys are collected
        this.keys = [];      // { id, name, first, ... } in the order they were pressed
    }

    get on() { return !!this.magic; }

    changed() {
        this.onChange(this.on ? { magic: this.magic, names: this.keys.map(key => key.name) } : null);
    }

    // The magic key was pressed
    press(code) {
        if (!this.on) {
            this.magic = code;
            this.changed();
            return;
        }
        const { keys } = this;
        this.end();
        // Ctrl and the like count for all other keys, so they go down first
        if (keys.length) this.sendAll([...keys.filter(key => key.first), ...keys.filter(key => !key.first)]);
    }

    // Returns whether the key is a new one
    add(key) {
        if (this.keys.length >= this.max || this.keys.some(k => k.id === key.id)) return false;
        this.keys = [...this.keys, key];
        this.changed();
        return true;
    }

    // Takes out a key, or the last one
    remove(id) {
        const last = this.keys.length - 1;
        const keys = this.keys.filter((key, i) => (id ? key.id !== id : i !== last));
        if (keys.length === this.keys.length) return;
        this.keys = keys;
        this.changed();
    }

    // Forgets the keys. None of them is down on the remote computer.
    end() {
        if (!this.on) return;
        this.magic = '';
        this.keys = [];
        this.changed();
    }
}
