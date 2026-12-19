// Ticket 56: copy for live images (placeholder states, fullscreen viewer).
// Kept in its own file because en-US.ts is at the 800-line limit; merged into
// the chatImage namespace by i18n/index.ts.
export default {
  chatImage: {
    // Image bubble (placeholder frame and preview).
    alt: 'Image',
    loading: 'Loading image…',
    // Placeholder states (ADR-0015: offline means the image stays on the
    // computer — the note says so plainly).
    offline: 'The assistant is offline, so the image cannot be shown right now',
    gone: 'This image is no longer on the computer',
    failed: 'The image could not be loaded',
    retry: 'Reload',
    // Fullscreen viewer.
    expand: 'View larger image',
    close: 'Close',
    originalLoading: 'Loading the original image…',
    originalFailed: 'The original image could not be loaded',
  },
}
