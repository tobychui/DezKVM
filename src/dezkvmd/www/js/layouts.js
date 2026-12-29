/*
    layouts.js — the keyboard layouts that the host knows (mod/keymap)

    The page shows what is printed on the keys of the remote computer. There is
    only one viewer, so one layout counts at a time.
*/
import { api } from './util.js';

let list = [], current = null;

// Keys that give no character, but have something printed on them in Japan
const JAPANESE = { Backquote: '半/全', NonConvert: '無変換', Convert: '変換', KanaMode: 'かな' };

export async function loadLayouts() {
    if (!list.length) list = await api('GET', '/api/v1/layouts');
}
export const layouts = () => list;
export function useLayout(id) { current = list.find(l => l.id === id) || list[0] || null; }
export const layout = () => current || { id: 'us', name: 'English (US)', keys: {} };

// What is on a key: without Shift, with it and with AltGr
export function onKey(code) {
    const now = layout();
    return now.keys[code] || [now.id === 'jp' && JAPANESE[code] || '', '', ''];
}
