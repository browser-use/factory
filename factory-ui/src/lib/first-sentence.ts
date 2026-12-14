const MAX = 200;
const BLOCK = /^[ \t]*(?:#{1,6}[ \t]+|>[ \t]?|[-*+][ \t]+|\d+[.)][ \t]+|\|)/;

export function firstSentence(markdown: string): string {
  const lines = markdown
    .replace(/(```|~~~)[\s\S]*?(?:\1|$)/g, "\n")
    .replace(/!\[[^\]]*\]\([^)]*\)/g, "")
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .split("\n");
  const words = (line: string) => /[\p{L}\p{N}]/u.test(line);
  const first = lines.findIndex(words);
  if (first < 0) return "";
  let para = lines[first].replace(BLOCK, "");
  for (const line of lines.slice(first + 1)) {
    if (!line.trim() || BLOCK.test(line) || !words(line)) break;
    para += ` ${line.trim()}`;
  }
  para = para
    .replace(/[*_~`|]/g, "")
    .replace(/\s+/g, " ")
    .trim();
  const end = /[.!?]["'”’)\]]*(?=\s|$)|[。！？]/.exec(para);
  const sentence = end ? para.slice(0, end.index + end[0].length) : para;
  if (sentence.length <= MAX) return sentence;
  const cut = sentence.slice(0, MAX);
  const space = cut.lastIndexOf(" ");
  return `${(space > MAX / 2 ? cut.slice(0, space) : cut).replace(/[\s,;:]+$/, "")}…`;
}
