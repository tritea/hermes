// Ticket 70: wording for the inbox hold card, notice detail and session
// detail note entry after moving them onto interjection. Its own file because
// zh-CN.ts hit the 800-line cap; deep-merged into the holdInterject namespace
// by i18n/index.ts. Plain wording only (see the plain-language guard).
export default {
  holdInterject: {
    noAgent: 'Could not find the assistant for this computer, so you cannot leave a note here right now',
    remoteRow: 'This conversation is running on the web side; open the chat page to send a message directly',
    loading: 'Getting the latest status of this conversation…',
    loadFailed: 'Could not get the latest status of this conversation yet; please try again later',
  },
}