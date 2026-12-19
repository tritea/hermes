// Ticket 60: copy for ending a conversation and the "open conversations"
// group. Kept in its own file because en-US.ts is at the 800-line limit;
// merged into the chatEnd namespace by i18n/index.ts.
export default {
  chatEnd: {
    // Header of the pinned group: conversations still holding a process
    // under this assistant (the count is rendered next to it).
    openTitle: 'Open conversations',
    // Accessible name and tooltip of the row's End button: ends the process,
    // as opposed to stopping just the current turn.
    rowEnd: 'End',
    // Fallback when ending fails without a plain-language server message
    // (offline 409 responses carry their own copy).
    endFailed: "Couldn't end this conversation. Try again.",
  },
}
