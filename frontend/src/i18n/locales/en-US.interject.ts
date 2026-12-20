// Ticket 67: interject — leave a note for the conversation on the computer,
// delivered when its turn ends (plan §1.6). Its own file because zh-CN.ts hit
// the 800-line cap; deep-merged into the chatInterject namespace by
// i18n/index.ts. Plain wording only (see the plain-language guard).
export default {
  chatInterject: {
    placeholder: 'Leave a note for the conversation on your computer',
    send: 'Leave note',
    noteRunning: 'A turn is running on the computer; this note goes over when it ends — an ongoing turn cannot be interrupted',
    noteIdle: 'The conversation on the computer is idle; the note arrives after its next turn finishes',
    noteEnded: 'This conversation on the computer is closed; the note arrives after you reopen it and finish a turn',
    noteOffline: 'The assistant on the computer is offline; you can leave a note once it is back',
    noteNoFollow: 'Not viewing progress yet: tap “View progress” to see the latest content from the computer here',
    queued: 'Left for the conversation on the computer; delivered when its turn ends',
    deliveredTurnEnd: 'Delivered: the conversation on the computer carried on',
    deliveredFollowup: 'Delivered: the conversation on the computer continued from this note',
    cancelled: 'Cancelled',
    expired: 'The conversation never picked it up; this note expired',
    revoke: 'Revoke',
    noHook: 'The Hermes hook is not installed on this computer, so notes cannot reach the conversation; the input box appears once it is set up',
    holdWaiting: 'The conversation on the computer is waiting for you — {seconds}s left',
    endHold: 'End the wait',
    holdEnded: 'This wait has ended',
    failed: 'The note did not go through, please try again later',
  },
}
