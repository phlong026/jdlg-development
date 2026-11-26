# eventsource-parser core

This directory vendors the unmodified, transport-independent core of
[rexxars/eventsource-parser](https://github.com/rexxars/eventsource-parser).

- Version: `v4.1.3`
- Commit: `f46b5575f72682527ed936763983bdda0e1283f5`
- License: MIT, included verbatim in `LICENSE`
- Source files: `src/index.ts`, `src/parse.ts`, `src/errors.ts`, `src/types.ts`
- `upstream.json` records SHA-256 hashes of the exact upstream files.

`miniprogram/scripts/build-agent-parser.js` uses the repository's existing
TypeScript runtime to emit deterministic CommonJS into
`miniprogram/miniprogram/utils/vendor/eventsource-parser/`. It rewrites relative
`.ts` import extensions to `.js`; the upstream source is unchanged. `--check`
checks the pin, source hashes and generated output without writing files.

Only the parser and error class enter the app. The package's stream adapter,
browser transports, Fetch, TransformStream and Node runtime modules are excluded.
The Agent client separately bounds UTF-8 bytes, complete event data and the whole
connection. It commits a cursor only after an event has been applied; the parser's
`onId` callback does not commit application state. Incomplete EOF frames are
discarded and recovered through the authoritative Run snapshot.
