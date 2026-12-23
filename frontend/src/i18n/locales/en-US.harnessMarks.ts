// Ticket 76: copy for collapsed CLI-injected tag lines (IDE open/select,
// commands with their output, counted system notes). Kept in its own file
// because en-US.ts is at the 800-line limit; merged into the chatHarnessMarks
// namespace by i18n/index.ts. The one-line copy is a collapsed view; the raw
// text lives in the expandable area.
export default {
  chatHarnessMarks: {
    // IDE opened file: file is the path extracted from the injected tag;
    // when it cannot be extracted the component falls back to the first
    // line of the raw text instead of this key.
    ideOpened: 'Opened {file} in the IDE',
    // IDE selection: brief is "file:start-end"; when it cannot be extracted
    // the next line omits the brief.
    ideSelected: 'Selected {brief} in the IDE',
    ideSelectedPlain: 'Selected content in the IDE',
    // Fallback (review n5): the line shown when a mark yields no ingredients
    // at all (e.g. an empty tag).
    ideGeneric: 'IDE context',
    // Command and its output: command is "/cmd args" or the older bare
    // command; with an adjacent output segment use the "· output" variant,
    // and a lone output segment degrades to "Command output".
    commandRun: 'Ran {command}',
    commandRunOutput: 'Ran {command} · output',
    commandOutput: 'Command output',
    // System notes (system-reminder / task-notification / Caveat lines /
    // local-command-caveat tags) merged into one counted line: n is the
    // number of segments; the raw text of each is in the expandable area.
    // Plural forms per count (review n4).
    reminders: '{n} system note | {n} system notes',
  },
}
