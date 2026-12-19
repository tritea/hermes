// Ticket 62: copy for folding the work process (the process bar, hints after
// expanding). Kept in its own file because en-US.ts is at the 800-line limit;
// merged into the chatProcess namespace by i18n/index.ts.
export default {
  chatProcess: {
    // Bar of a process group that carries work narration (ticket 62): N
    // counts tool calls only; steps-only groups keep the old wording of
    // sessions.chatStepsSummary.
    bar: 'Process · {n} steps · {tools}',
    // Hint after expanding: the group lists this turn's narration and steps
    // in their original order.
    expandedHint: 'How this turn went:',
  },
}
