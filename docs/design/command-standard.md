# The kongkow command standard

Grammar, names, flags and output. Wider rules: [principles.md](principles.md).
Words: [message-style.md](message-style.md).

## Grammar

The tree and every verb are in [command-structure-v1.md](command-structure-v1.md);
`kongkow schema` lists the tree as built.

| Kind of thing | Form | Example |
|---|---|---|
| What you connect | `kongkow channel PROVIDER VERB NAME` | `kongkow channel telegram add tg --chat 123 --credential tg-bot` |
| kongkow's own | `kongkow NOUN VERB [NAME]` | `kongkow post publish hello --to tg` |
| Built-in and cross-type | `kongkow VERB` | `kongkow list`, `kongkow test tg`, `kongkow status` |

A word that is no command, a removed one included, is a usage error at
every level.

## Names

A name a person chooses (a credential, a channel, a post, a group, a
bookmark, and the name `--credential` takes) is 1 to 64 characters of
`a-z`, `0-9`, `-` and `_`, starting with a letter or digit. `add`,
`create` and `rename` refuse any other new name with `USAGE`. A name stored
by an earlier version keeps working wherever a person names something that
exists, `credential KIND edit` and `--credential` included.

Every value from outside kongkow (a stored field, a flag, a service's
answer, an error from the system) reaches text output through `out.Show`:
as it is when it holds only ASCII letters, digits and `._-/:@%+=,~` (one
word, enough for a name, a host, a path, a time or a link), otherwise in
double quotes with line breaks, tabs, control and invisible characters,
backticks, `$` and `!` escaped, so nothing in it reads as a line of its
own, as kongkow's own words or as a command. `!` is written `\x21`, as
inside double quotes a shell expands it from its history, and a copied line
would run changed. A value with a space is always quoted.

In text output on stdout (lists, titles, notes) a quoted value wider than 38
columns is cut: its start and its end stay inside the quotes, `…` marks
the cut, and the number of characters of the whole value follows the
quotes, as in `"mkdir /home/me/pos…: not a directory" (120 characters)`.
At a terminal, `out.Wrap` fills a line to the width, at most 80 columns,
and breaks it only at a space outside quotes and outside that mark; a
wrapped line is indented 2 columns. So on a terminal 40 columns wide or
wider a quoted value opens and closes on one row, and no row starts with
text from inside one. 38 is that narrowest width less the indent. A value
of plain characters has no space and is shown whole, so a link or a path
stays usable. JSON keeps every value whole, and a command that cut a value
says so on stderr: `A long value is cut in the text above; -o json shows it
whole.`

What a person must read to the end is never cut at 38 columns: errors,
hints, warnings and the `NOTICE` line on stderr, and on stdout the warning,
error, detail and reason of a result row and how an item ended (`post
publish`, `channel PROVIDER test`, `schedule list`, `status`, `doctor`,
`audit list`; `Lines.Fullf`). The text of an error, a stored one in a row included, and the reason in a `NOTICE` line
are kept up to 4096 bytes, and `[cut: N more bytes]` follows a longer one. At
a terminal a value too wide for a row goes whole on rows that each start
with `  | `.

The show commands (`channel PROVIDER show`, `post show`, `group show`,
`bookmark show`, `schedule show`) write a field too wide for a line whole, on rows of its
own after its key, each starting with `  | ` and escaped as above, the
way `post show` writes a post's body. A body line wider than a row goes
on on the next marked row.

Code builds text with `out.Sayf`, `out.Errorf`, `out.Errf` and
`out.Lines`. They show every argument that is not a number or a bool,
whatever its type, and take only a constant as the format. An error that
is kept to be shown later (a scheduled item's result, an audit entry, a
failed channel in `post publish`) is saved as `out.Plain` writes it: the
service's or the system's own text with the secret taken out, no value
quoted, so it is quoted once when shown.

`TestOutsideTextGoesThroughOut` in `internal/out` reads the code outside
that package with its types, so another name for an import, a type alias
or a local variable hides nothing. It fails on:

- a call into `fmt`, `log`, `log/slog`, `text/template`, `html/template`
  or `reflect`; any `Print` method but the printer's; `cobra.CheckErr`
  and the writers cobra hands out;
- `os.Stdout` or `os.Stderr` used for anything but its `Fd` or as an
  argument of a function of `out`; `os.OpenFile`, `os.Create` or
  `os.WriteFile` of a constant name under `/dev/` or `CON`, `CONOUT$`,
  `CONERR$`;
- a raw system call or a write of `syscall`, `golang.org/x/sys/unix` or
  `golang.org/x/sys/windows` (`Syscall*`, `RawSyscall*`, `Write*`,
  `Pwrite*`, `Sendfile`, `Splice`, `Tee`, `Vmsplice`), `os.NewFile`,
  `Printer.W`, and anything of `unsafe`;
- the builtin `print` and `println`, and `panic` with text that is not a
  constant;
- an `out.Error` made or changed by hand, or `Error.Map` with a function
  kongkow does not declare (a function literal or a variable);
- `out.Said`, `errors.New` or a format made from text that is not a
  constant; a conversion to a type that holds `out.Said`; a generic
  function made for such a type; a text function taken as a value;
- a pointer to a value that holds `out.Said` handed to a function of
  another module, such as `json.Unmarshal`, which could write into it.

`TestTheRuleCatchesEveryBypass` plants each of these in
`internal/out/testdata/bypass` and fails when one is not caught.

What the test does not see: a terminal opened by a name built at run
time; the body of a declared function passed to `Error.Map`; a method of
a generic type made for `out.Said`; cgo, assembly and `go:linkname`; a
child process that inherits the terminal; and code in another module.
No code in kongkow does any of these today. The test reads the files
that build on the system it runs on. CI runs it on Linux and Windows, so
`internal/sealdb/sync_darwin.go` is read only when the tests run on a
Mac.

A new chat, server, folder, title, path, tag, URL, user or note that holds a control
character is refused with `USAGE`; a post's body is text and keeps line
breaks and tabs, and `post show` marks each of its lines with `  | `. JSON keeps the exact value and writes invisible and
control characters as `\u` escapes.

A hint never copies a name, a host or another stored field into a
command: it writes `NAME` or `https://YOUR-INSTANCE`, and the prose names
the thing.

## Verbs

The closed list of verbs, one meaning each, is section 3 of
[command-structure-v1.md](command-structure-v1.md). `ls`, `rm` and `mv`
are accepted for `list`, `remove` and `rename`.

## Flags

- `-o json|text`: output format (default: text at a terminal, json when piped)
- `--dry-run`: show what would change / publish without doing it
- `--yes`: a person confirmed an action that needs one; from an AI agent it does not count

No `--json`, `--quiet` or TUI.

## Errors

Typed errors via `out.Errf` with stable `code`, `message`, `hint` and exit
code. Agents read `error.hint`.
