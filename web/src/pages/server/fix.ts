// The fixes written by doctor (internal/install/health.go and the packages it
// calls) are sentences with the commands inline: "Run sudo docker start X, then
// look at sudo docker logs --tail 50 X." A command starts at "sudo" and stops
// at a comma, a semicolon, a colon, a parenthesis, a double quote, a full stop
// followed by a space or the end, or a linking word. Only what looks like a
// complete command is copied: sudo, a program and an argument (or one of the
// programs complete without one, sudo reboot), with no "…" or "<name>"
// placeholder; the rest is read ("sudo rm" alone is not a command).
//
// The wording is pinned by internal/install/testdata/fix-commands.json, read
// by internal/install/fix_commands_test.go (the Go sentences) and by fix.test.ts
// (this parser): change one side, change the table, then the other side.
const COMMAND = /\bsudo [^\s,;:()"][^,;:()"]*?(?=\s+(?:then|or|and|for|to|again|if)\b|\s*[,;:)"]|\.(?:\s|$)|$)/g;
const PLACEHOLDER = /…|<[^>]*>/;
const BARE = ["sudo reboot"];

// fixCommands: the commands of a fix, in order, without duplicates.
export function fixCommands(fix: string): string[] {
  const out: string[] = [];
  for (const m of fix.matchAll(COMMAND)) {
    const cmd = m[0].trim();
    const complete = cmd.split(/\s+/).length >= 3 || BARE.includes(cmd);
    if (complete && !PLACEHOLDER.test(cmd) && !out.includes(cmd)) out.push(cmd);
  }
  return out;
}
