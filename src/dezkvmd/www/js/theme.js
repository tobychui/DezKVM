/*
    theme.js — light or dark

    The host settings say how the pages look: light, dark or auto (as this
    device does). dezkvmd writes them into the <html> element. Everybody can
    choose something else for their own browser, see theme-switch.js. The
    viewer has a theme of its own. A page in a frame looks like the page
    around it.
*/
(function () {
    'use strict';

    const THEMES = ['light', 'dark', 'auto'];
    const deviceDark = window.matchMedia('(prefers-color-scheme: dark)');
    let themeOf = 'page';

    const key = name => 'dezkvm.' + name + 'Theme';

    // name is 'page' or 'viewer'
    function theme(name) {
        let chosen = null;
        try { chosen = localStorage.getItem(key(name)); } catch (e) { /* not allowed here */ }
        return THEMES.includes(chosen) ? chosen : document.documentElement.dataset[name + 'Theme'];
    }

    function isDark() {
        if (window.parent !== window) {
            try { return window.parent.document.body.classList.contains('dez-dark'); } catch (e) { /* another site */ }
        }
        const now = theme(themeOf);
        return now === 'dark' || (now === 'auto' && deviceDark.matches);
    }

    function dezApplyTheme() {
        if (!document.body) return;
        document.body.classList.toggle('dez-dark', isDark());
        window.dispatchEvent(new Event('dez-theme'));
        document.querySelectorAll('iframe').forEach(function (frame) {
            try {
                if (frame.contentWindow && typeof frame.contentWindow.dezApplyTheme === 'function') {
                    frame.contentWindow.dezApplyTheme();
                }
            } catch (e) { /* another site, or not loaded yet */ }
        });
    }
    window.dezApplyTheme = dezApplyTheme;

    // Which of the two themes counts now: 'page' or 'viewer'
    window.dezSetTheme = function (name) { themeOf = name; dezApplyTheme(); };
    // The host settings changed
    window.dezThemes = function (page, viewer) {
        Object.assign(document.documentElement.dataset, { pageTheme: page, viewerTheme: viewer });
        dezApplyTheme();
    };
    window.dezTheme = theme;
    // This browser wants its own
    window.dezChooseTheme = function (name, chosen) {
        try { localStorage.setItem(key(name), chosen); } catch (e) { /* not allowed here */ }
        dezApplyTheme();
    };
    deviceDark.addEventListener('change', dezApplyTheme);
    window.addEventListener('storage', dezApplyTheme); // another tab chose

    if (document.body) {
        dezApplyTheme();
    } else {
        document.addEventListener('DOMContentLoaded', dezApplyTheme);
    }
})();
