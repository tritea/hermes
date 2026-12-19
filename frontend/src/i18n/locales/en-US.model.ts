// Ticket 58: copy for offered models and effort levels. It lives in its own
// file because zh-CN.ts/en-US.ts are at the 800-line cap; i18n/index.ts deep
// merges it into the chatModel namespace, and the sessions section only adds
// the new rejection reason. Terms follow GLOSSARY.md: model, effort level,
// remote assistant.
export default {
  chatModel: {
    model: 'Model',
    effort: 'Effort',
    defaultModel: 'Default',
    defaultEffort: 'Default (unspecified)',
    effort_low: 'Low',
    effort_medium: 'Medium',
    effort_high: 'High',
    effort_max: 'Max',
    nextTurn: 'Applies next turn',
    switchTitle: 'Switch model',
    switching: 'Switching…',
    switchFailed: 'Could not switch, please try again',
    offline: 'The remote assistant is offline, so switching is unavailable right now',
    paused: 'The remote assistant is paused',
    // An old remote assistant does not understand the switch request
    // (unknown_frame): ask for an update instead of showing an error.
    outdated: 'Please update the remote assistant on this computer before switching models',
  },
  sessions: {
    // The only key added to the closed rejection vocabulary (ticket 58): the
    // conversation's choice stopped being offered after a config change.
    chatReject_model_not_allowed:
      'This computer can no longer use this model; pick another at the top of the conversation',
  },
} as const