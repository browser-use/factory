// Side chats have their own history and stream, not the conversation item contract.
const TAGS =
  /^(?:[ \t]*\[(?:quiet|notify|(?:task|card|area|state):[^[\]\n]*)\][ \t]*(?:\r?\n)?)+/;
export const sideReplyText = (text: string) => text.replace(TAGS, "");

export const isQuiet = (it: { quiet?: boolean; running?: boolean }) =>
  it.quiet === true && !it.running;
