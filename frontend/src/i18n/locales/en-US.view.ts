// Ticket 65: view progress — copy for the read-only follow entry and page.
// Kept in its own file because en-US.ts is at the 800-line limit; merged into
// the chatView namespace by i18n/index.ts.
export default {
  chatView: {
    action: 'View progress',
    actionHint: 'Read-only: see the latest content on the computer without starting a process',
    offlineHint:
      "The remote assistant on the computer is offline, so the full content isn't visible for now; it will catch up automatically when back online",
    viewNote: 'This shows the latest content of this conversation on the computer; to keep chatting, continue on the computer',
    approvalNote: 'Approval cards still appear here, and you can approve or decline right here',
    ambiguous: 'Several remote assistants can see this folder, so there is no way to tell which one should read it',
    noAgent: 'No remote assistant is available yet',
    failed: "Couldn't view progress, please try again later",
  },
}