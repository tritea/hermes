// Ticket 65: failure copy for viewing a computer conversation; ticket 68 removed
// the "view progress" entry and its notes, keeping only the fallback failure.
// Kept in its own file because en-US.ts is at the 800-line limit; merged into
// the chatView namespace by i18n/index.ts.
export default {
  chatView: {
    failed: "Couldn't view progress, please try again later",
  },
}
