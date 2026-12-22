// Ticket 68: copy for the unified conversation (plan §2.6, namespace
// chatConversation) — four status words, offline note, continue on the
// computer, make a copy and continue, no assistant, only on the computer;
// ticket 73 adds message-level notes for the unified say route (web paths).
// Its own file because the old locale files hit the 800-line cap;
// deep-merged by i18n/index.ts. Plain wording only (see the plain-language
// guard): assistant / allowed folders / leave a note.
export default {
  chatConversation: {
    state: {
      localRunning: 'Running on the computer',
      localWaiting: 'Waiting for your reply on the computer',
      webRunning: 'Running on the web',
      none: 'Not running',
    },
    stateOfflineNote: 'The remote assistant on the computer is offline; you can continue on the web or leave a note once it is back',
    // Ticket 73: message-level notes for the unified say route (web paths;
    // instruction paths reuse the chatInterject copy).
    route: {
      webDirect: 'Sent to the running web conversation',
      webResume: 'Continued on the web',
    },
    continueOnComputer: 'Continue on the computer',
    continueOnComputerWarn: 'This ends the web-side process; reopen this conversation on your computer to continue.',
    continueOnComputerDone: 'The web side has ended; reopen this conversation on your computer to continue',
    fork: 'Make a copy and continue',
    noAgent: 'This folder is not within any remote assistant’s allowed folders, so you cannot continue on the web',
    onlyComputer: 'Only on the computer',
    staleScanNote: 'The remote assistant on the computer is offline; showing the results of the last scan',
  },
}