// Ticket 61: copy for the fullscreen button (global entry, the hint when the
// browser cannot go fullscreen). Kept in its own file because en-US.ts is at
// the 800-line limit; merged into the chatFullscreen namespace by
// i18n/index.ts. The existing chatSidebar.fullscreen / exitFullscreen keys
// stay in use.
export default {
  chatFullscreen: {
    // Hint shown on tap when the browser cannot go fullscreen (ticket 61:
    // the button stays visible, tapping must say something useful).
    unsupported: "This browser can't go fullscreen. Open this page in Chrome, or add it to your home screen.",
  },
}
