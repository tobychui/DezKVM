/*
    sha256.js — SHA-256 of some bytes. Browsers have it built in, but only
    for pages that came over HTTPS. The other way is for a proxy without it.
*/
const K = new Uint32Array(64), START = new Uint32Array(8);
{
    // The first 32 bits behind the point of the roots of the prime numbers
    const bits = x => (x - Math.floor(x)) * 2 ** 32;
    for (let n = 2, found = 0; found < 64; n++) {
        let prime = true;
        for (let d = 2; d * d <= n; d++) if (n % d === 0) prime = false;
        if (!prime) continue;
        if (found < 8) START[found] = bits(Math.sqrt(n));
        K[found++] = bits(Math.cbrt(n));
    }
}

export function plainSHA256(data) { // Uint8Array
    const state = START.slice(), w = new Uint32Array(64), tail = data.length % 64;
    const end = new Uint8Array(tail < 56 ? 64 : 128); // the rest with its padding
    end.set(data.subarray(data.length - tail));
    end[tail] = 0x80;
    const lengths = new DataView(end.buffer);
    lengths.setUint32(end.length - 8, Math.floor(data.length / 2 ** 29));
    lengths.setUint32(end.length - 4, data.length << 3);
    const block = (view, at) => {
        for (let i = 0; i < 16; i++) w[i] = view.getUint32(at + i * 4);
        for (let i = 16; i < 64; i++) {
            const a = w[i - 15], b = w[i - 2];
            w[i] = w[i - 16] + w[i - 7] + ((a >>> 7 | a << 25) ^ (a >>> 18 | a << 14) ^ a >>> 3) + ((b >>> 17 | b << 15) ^ (b >>> 19 | b << 13) ^ b >>> 10);
        }
        let [a, b, c, d, e, f, g, h] = state;
        for (let i = 0; i < 64; i++) {
            const x = h + ((e >>> 6 | e << 26) ^ (e >>> 11 | e << 21) ^ (e >>> 25 | e << 7)) + (e & f ^ ~e & g) + K[i] + w[i] | 0;
            const y = ((a >>> 2 | a << 30) ^ (a >>> 13 | a << 19) ^ (a >>> 22 | a << 10)) + (a & b ^ a & c ^ b & c) | 0;
            h = g; g = f; f = e; e = d + x | 0; d = c; c = b; b = a; a = x + y | 0;
        }
        [a, b, c, d, e, f, g, h].forEach((v, i) => { state[i] += v; });
    };
    const view = new DataView(data.buffer, data.byteOffset, data.length);
    for (let at = 0; at + 64 <= data.length; at += 64) block(view, at);
    for (let at = 0; at < end.length; at += 64) block(lengths, at);
    const out = new Uint8Array(32), result = new DataView(out.buffer);
    state.forEach((v, i) => result.setUint32(i * 4, v));
    return out;
}

export const sha256 = async data => (globalThis.crypto && crypto.subtle ? new Uint8Array(await crypto.subtle.digest('SHA-256', data)) : plainSHA256(data));
export const hex = bytes => [...bytes].map(b => b.toString(16).padStart(2, '0')).join('');
