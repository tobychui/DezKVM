/*
    dez-ui.js

    DezKVM shared UI kit behaviours. Replaces the Fomantic-UI javascript with
    small custom implementations exposing the same jQuery plugin APIs that the
    existing code base calls ($.toast, .modal(), .progress(), .checkbox(),
    .slider(), .dropdown()).

    Requires jQuery. Styles live in css/dez-ui.css.
*/

(function ($) {
    'use strict';

    if (!$) {
        console.error('dez-ui.js requires jQuery');
        return;
    }

    /* =================================================== toast ($.toast) */

    // Only what is in the full screen element can be seen
    function fullScreenPart() {
        const part = document.fullscreenElement;
        return part && part !== document.documentElement ? part : null;
    }

    function toastRegion() {
        const home = fullScreenPart() || document.body;
        let region = document.getElementById('dez-toast-region');
        if (!region) {
            region = document.createElement('div');
            region.id = 'dez-toast-region';
        }
        if (region.parentNode !== home) home.appendChild(region);
        return region;
    }

    // The messages of a page in a frame belong to those of the page around it
    function outerToast() {
        try {
            const outer = window.frameElement && window.parent.jQuery;
            return outer && !fullScreenPart() ? outer.toast : null;
        } catch (e) { return null; }
    }

    $.toast = function (opts) {
        opts = opts || {};
        const outer = outerToast();
        if (outer) { outer(opts); return; }
        const box = document.createElement('div');
        box.className = 'toast-box ' + (opts.class || '');

        const msg = document.createElement('div');
        msg.innerHTML = opts.message || '';
        box.appendChild(msg);

        let sticky = false;
        if (Array.isArray(opts.actions) && opts.actions.length > 0) {
            sticky = true; // toasts with actions stay until a choice is made
            const actionsRow = document.createElement('div');
            actionsRow.className = 'toast-actions';
            opts.actions.forEach(function (action) {
                const btn = document.createElement('button');
                btn.className = 'ui ' + (action.class || 'basic') + ' button';
                btn.textContent = action.text || 'OK';
                btn.addEventListener('click', function () {
                    try { if (action.click) action.click.call(box); } catch (e) { console.error(e); }
                    box.remove();
                });
                actionsRow.appendChild(btn);
            });
            box.appendChild(actionsRow);
        }

        toastRegion().appendChild(box);

        if (typeof opts.onVisible === 'function') {
            try { opts.onVisible.call(box); } catch (e) { /* legacy hook, ignore */ }
        }

        if (!sticky) {
            const duration = typeof opts.duration === 'number' ? opts.duration : 3500;
            if (duration > 0) {
                setTimeout(function () {
                    box.style.opacity = '0';
                    box.style.transition = 'opacity 0.25s';
                    setTimeout(function () { box.remove(); }, 260);
                }, duration);
            }
        }else if (typeof opts.duration === 'number' && opts.duration > 0) {
            //Explicity decalre durations
            setTimeout(function () {
                box.style.opacity = '0';
                box.style.transition = 'opacity 0.25s';
                setTimeout(function () { box.remove(); }, 260);
            }, opts.duration); 
        }
        return $(box);
    };

    /* ==================================================== modal (.modal) */

    let dimmerEl = null;
    let activeModal = null;

    function getDimmer() {
        if (!dimmerEl) {
            dimmerEl = document.createElement('div');
            dimmerEl.className = 'dez-dimmer';
            dimmerEl.addEventListener('mousedown', function (e) {
                if (e.target !== dimmerEl || !activeModal) return;
                const cfg = $(activeModal).data('dez-modal-cfg') || {};
                if (cfg.closable === false) return;
                hideModal(activeModal);
            });
            document.body.appendChild(dimmerEl);
        }
        return dimmerEl;
    }

    function showModal(el) {
        const dimmer = getDimmer();
        if (activeModal && activeModal !== el) hideModal(activeModal);
        if (el.parentElement !== dimmer) dimmer.appendChild(el);
        dimmer.classList.add('active');
        el.classList.add('active');
        activeModal = el;
    }

    function hideModal(el) {
        el.classList.remove('active');
        if (dimmerEl) dimmerEl.classList.remove('active');
        if (activeModal === el) activeModal = null;
        const cfg = $(el).data('dez-modal-cfg') || {};
        if (typeof cfg.onHidden === 'function') {
            try { cfg.onHidden.call(el); } catch (e) { console.error(e); }
        }
    }

    function wireModalButtons(el) {
        if (el.dataset.dezModalWired) return;
        el.dataset.dezModalWired = '1';
        $(el).on('click', '.approve, .positive, .ok', function () {
            const cfg = $(el).data('dez-modal-cfg') || {};
            let result = true;
            if (typeof cfg.onApprove === 'function') {
                try { result = cfg.onApprove.call(el); } catch (e) { console.error(e); result = true; }
            }
            if (result !== false) hideModal(el);
        });
        $(el).on('click', '.deny, .cancel, .negative', function () {
            const cfg = $(el).data('dez-modal-cfg') || {};
            let result = true;
            if (typeof cfg.onDeny === 'function') {
                try { result = cfg.onDeny.call(el); } catch (e) { console.error(e); result = true; }
            }
            if (result !== false) hideModal(el);
        });
        // Modal header/content close icons
        $(el).on('click', '> .close.icon, > i.close', function () { hideModal(el); });
    }

    $.fn.modal = function (arg) {
        this.each(function () {
            const el = this;
            wireModalButtons(el);
            if (typeof arg === 'object' && arg !== null) {
                $(el).data('dez-modal-cfg', arg);
            } else if (arg === 'show') {
                showModal(el);
            } else if (arg === 'hide') {
                hideModal(el);
            } else if (arg === 'toggle') {
                el.classList.contains('active') ? hideModal(el) : showModal(el);
            }
        });
        return this;
    };

    /* ============================================== progress (.progress) */

    $.fn.progress = function (opts) {
        this.each(function () {
            const el = this;
            let bar = el.querySelector('.bar');
            if (!bar) {
                bar = document.createElement('div');
                bar.className = 'bar';
                el.insertBefore(bar, el.firstChild);
            }
            if (typeof opts === 'object' && opts !== null && typeof opts.percent !== 'undefined') {
                const pct = Math.max(0, Math.min(100, Number(opts.percent) || 0));
                bar.style.width = pct + '%';
                const txt = bar.querySelector('.progress');
                if (txt) txt.textContent = Math.round(pct) + '%';
            }
        });
        return this;
    };

    /* ============================================== checkbox (.checkbox) */

    $.fn.checkbox = function (behavior) {
        this.each(function () {
            const input = this.tagName === 'INPUT' ? this : this.querySelector('input[type="checkbox"]');
            if (!input) return;
            if (behavior === 'check') input.checked = true;
            else if (behavior === 'uncheck') input.checked = false;
            else if (behavior === 'toggle') input.checked = !input.checked;
            // object opts / init: nothing to do, CSS handles the visuals
        });
        return this;
    };

    /* ================================================== slider (.slider) */

    $.fn.slider = function (arg, value) {
        let ret = this;
        this.each(function () {
            const el = this;
            let api = $(el).data('dez-slider');

            if (typeof arg === 'object' && arg !== null) {
                // init: build range input + value bubble
                const cfg = arg;
                el.classList.add('dez-slider');
                el.innerHTML = '';
                const range = document.createElement('input');
                range.type = 'range';
                range.min = cfg.min != null ? cfg.min : 0;
                range.max = cfg.max != null ? cfg.max : 100;
                range.step = cfg.step != null ? cfg.step : 1;
                range.value = cfg.start != null ? cfg.start : range.min;
                const bubble = document.createElement('span');
                bubble.className = 'dez-slider-value';
                bubble.textContent = range.value;
                el.appendChild(range);
                el.appendChild(bubble);

                range.addEventListener('input', function () {
                    bubble.textContent = range.value;
                });
                range.addEventListener('change', function () {
                    bubble.textContent = range.value;
                    if (typeof cfg.onChange === 'function') {
                        cfg.onChange.call(el, Number(range.value));
                    }
                });

                api = {
                    set: function (v) { range.value = v; bubble.textContent = range.value; },
                    get: function () { return Number(range.value); }
                };
                $(el).data('dez-slider', api);
            } else if (arg === 'set value' && api) {
                api.set(value);
            } else if (arg === 'get value' && api) {
                ret = api.get();
            }
        });
        return ret;
    };

    /* ======================================== dropdown (.dropdown, no-op) */
    // Native <select> elements are styled by dez-ui.css; the Fomantic
    // enhancement is intentionally not reproduced.
    $.fn.dropdown = function () { return this; };

})(window.jQuery);
