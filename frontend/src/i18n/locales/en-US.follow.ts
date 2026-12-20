// Ticket 64: copy for the follow status line (a one-line "the window on the
// computer has updates" note at the top of the chat; see GLOSSARY.md, follow).
// Kept in its own file because en-US.ts is at the 800-line limit; merged into
// the chatFollow namespace by i18n/index.ts.
export default {
  chatFollow: {
    justNow: 'Window on the computer: updated just now',
    minutesAgo: 'Window on the computer: updated {n} minutes ago',
    hoursAgo: 'Window on the computer: updated {n} hours ago',
  },
}
