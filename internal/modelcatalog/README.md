# Published model capacities

`models.dev.json.gz` is an unmodified gzip-compressed public dataset from
<https://models.dev/api.json>, retrieved 2026-10-28. Uncompressed SHA-256:
`ef0b84868031f00cfa0e4f9ac93599b79d07c932cc7587026c5a784e75a88c69`.
Source project: <https://github.com/anomalyco/models.dev> (MIT; see LICENSE).

BotsTeam loads this bundled snapshot offline. Explicit refresh requests only the
fixed public URL, without provider credentials, with bounded size/time and no
redirects. Refresh is process-local; restart restores the bundled snapshot.
Failures preserve the previous valid generation. No automatic background fetch.

The Go resolver was written for BotsTeam, informed by PI-Desktop's public
models.dev catalog design (`chilin11/PI-Desktop`, commit
`cb88131b34680afd45d931a37d4bd0a7893f29ed`); no source or private config is copied.
Only exact IDs and publisher/endpoint identities are used. A known provider is
kept scoped to that provider; an unanchored relay can use matching official
publisher records, otherwise matching records must agree per capacity field.
Unknown/ambiguous values remain explicitly generic. No model-family alias or
hardcoded model-capacity table. Catalog records do not enable model IDs.

Top-level user capacity fields override automatic values independently. The
current automatic generation is resolved for model views and each fresh private
Pi configuration, without rewriting the user's models.json. Reasoning exclusions,
unknown model fields and other application preferences are preserved.
