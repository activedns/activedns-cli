# activedns-cli

Command line client for [ActiveDNS](https://activedns.net), built on
[activedns-go](https://github.com/activedns/activedns-go) and packaged for Debian.

```
activedns query example.com
activedns query -limit 500 '*.example.com'
activedns query -json 192.0.2.0/24                        # JSON, one record per line
activedns query -format domain,ip -sep ';' example.com    # choose fields and separator
activedns combined -domain '*.example.com' -asn 64496     # needs your own ACTIVEDNS_TOKEN
activedns zones gov.it                                    # the zones a domain delegates
activedns version
```

By default each record is printed as `domain ip as time`, separated by spaces. `-format` picks the fields and
`-sep` changes the separator. An unknown value is printed as `-`, so every line has the same columns. `-json`
prints the whole record instead, and cannot be combined with `-format` or `-sep`. The fields are:

| field | what it holds |
| --- | --- |
| `domain` | the name that matched the query (see CNAMEs below) |
| `ip` | the address |
| `as` | the AS number holding the address |
| `time` | the latest observation, RFC 3339 in UTC |
| `cname_target` | the name that owns the address, when `domain` is an alias for it |
| `chain` | each matching alias down to the owner, hops joined by `>`, aliases by `|` |
| `known_as` | names pointing at the owner, on address, network and AS searches |

### CNAMEs

A record is held by the name that *owns* the address, which for a CNAME is the name at the end of the chain. Most
of `*.microsoft.com` ends up on Azure and Akamai, so `domain` is the name that **matched the query** rather than
the owner it leads to, and the owner is in `cname_target`:

```
$ activedns query -limit 2 -format domain,cname_target '*.microsoft.com'
api-eu.security.microsoft.com mps-mde-prd-weu-4-service-tag.westeurope.cloudapp.azure.com
docs.trip.microsoft.com -
```

A record whose own name answers the query is left alone, and its `cname_target` is `-`. This is the same rule the
web site's CSV export follows. `-json` is unchanged: it carries `domain` as the owner, with `aliases` beside it.

The CLI has its own public token built in, so it works without an account. Its limits on networks, pages and
rate are shared by everyone using it. Set `ACTIVEDNS_TOKEN` to use a token of your own instead; combined searches
need one.

### The status line, and `-q`

Each command writes one line of status to stderr, and `-q` leaves it out:

```
$ activedns query -limit 300 '*.example.com' > names.txt
# ActiveDNS (activedns.net): querying *.example.com ... done (237 records, 3 pages, 142 ms)
```

The count is what was printed, the pages only when there was more than one, and the time is how long it took.
A command that fails says `failed after 142 ms` instead of a count, so the error that follows is not read as
part of the answer. The site is named when it was asked; work done here says `# ActiveDNS:` alone.

The line is written when the command finishes, in one piece, so it never gets cut in half by the records. `-q`
silences everything on stderr, including the summaries from `markov-train` and `generate`, and never touches
stdout or the errors: the result is the same either way, so a pipe needs no `-q`.

### Progress on a terminal

When stderr is a terminal, the wait is shown on one line that is redrawn in place and erased when the work is
over, leaving the summary line above and nothing else:

```
querying *.google.com  [████████████░░░░░░░░] 61%  613/1000 records  7 pages  1.6 s
reading words.txt  [██████░░░░░░░░░░░░░░] 31%  1.2 MiB of 3.9 MiB  1.8 s
⠹ the zones it delegates  2.1 s
```

There is a meter when the end is known — the records a query will print, the candidates up to `-limit`, the
bytes of a wordlist — and a spinner when it is not, as while waiting for a first answer. Nothing is drawn in the
first 250 ms, so a fast command stays quiet, and the counts survive a narrow window: the meter is dropped before
them.

This is the same status, drawn differently, so it changes nothing else. stdout never sees it. It is left out
entirely by `-q`, by a pipe or a file on stderr, and by `TERM=dumb`; a cron job or a logged run gets the plain
one-line summary. When the records go to that same terminal the line is erased before each one is written, so it
stays the bottom line and the records come out exactly as they would through a pipe.

## Zones

`zones` lists the zones a domain delegates, as the ActiveDNS zone database knows them. One name per line and
nothing else on stdout, the most recently seen first:

```
activedns zones gov.it
activedns zones -json -limit 500 example.com      # with the dates each delegation was seen
```

A delegated zone and a name seen below a domain are different things, and they have different commands.
`agid.gov.it` is a zone of its own; `www.agid.gov.it` is a name in it, and names are what `query` answers:

```
activedns zones gov.it            # the 20 zones gov.it delegates
activedns query '*.agid.gov.it'   # the hostname and address records under one of them
```

A wildcard has to be under a registrable domain, so the API refuses `*.gov.it`, `*.it` and `*.co.uk` — for a
public suffix, `zones` is the question that has an answer. Note also that a wildcard search matches the records
of the names under the domain, and a record can point at a name outside it, such as a load balancer the zone
uses.

The list is what the database knows, which is not every zone that exists. `-limit` (100 by default, and one
request per 100 zones) can cut it short, and stderr says so when it does — as it does when the token will not
page deeper. An empty answer and a short one never read alike.

## Hostname candidates, offline

`markov-train`, `generate` and `markov-inspect` train a local model from a wordlist and suggest hostname
candidates from it. Nothing is resolved, nothing is scanned, and nothing is reported back. `markov-train` and
`markov-inspect` never reach the network at all, and neither does `generate` unless `-subzones` asks for the
zones a domain delegates; `-offline` forbids every call.

The whole flow, with any wordlist of one DNS label per line, optionally preceded by a count:

```
activedns markov-train -input words.txt -output words.mc
activedns markov-inspect -chain words.mc
activedns generate -chain words.mc -zone example.com -offline -limit 10000
```

The last command prints `www.example.com`, `api.example.com`, … one FQDN per line, cheapest first, with nothing
else on stdout — so it pipes straight into a resolver:

```
activedns generate -chain words.mc -zone example.com -offline -limit 10000 | dnsx -silent -rl 100
```

With `-subzones`, every zone the domain delegates becomes a starting point as well, and the target itself is
always among them. `-limit` counts unique candidates in total across all of them, not per zone, and
`-max-zones` caps the starting points:

```
activedns generate -chain words.mc -zone example.com -subzones -limit 10000
```

That asks the zone database for the zones, the one network call this part of the program makes. A local file of
known zones replaces it, and then nothing is sent at all:

```
printf 'dev.example.com\nprod.eu.example.com\ncustomer-12341.example.com\n' > zones.txt
activedns zones -zones-file zones.txt -offline example.com
activedns generate -chain words.mc -zone example.com \
  -subzones -zones-file zones.txt -offline -limit 10000 -output candidates.txt
```

Either way stderr reports how many starting points came from where, so a delegation is never mistaken for the
target itself.

`-words` gives the labels on their own, with no domain suffix, and `-exclude known.txt` leaves out names you
already have (they do not use up `-limit`):

```
activedns generate -chain words.mc -words -offline -limit 1000
```

### Counted input

A training line is either a bare label or a count and a label. The count is how often that label was observed,
and it scales the label's contribution to the transition probabilities, so the common names come out first:

```
148302 www
52140 mail
19840 api
www-01
```

A line without a count weighs 1, and the two forms may be mixed — `markov-train` says so on stderr, because a
file meant to carry counts that half carries them is usually a mistake. The reversed form `www 148302` is
reported as `first field is not a count` rather than skipped as an unusable label. `hostnames-counts.txt` in this
repository is a small example; its counts are invented, as its header says.

Weights made the model format version 2, so a `.mc` file written before this needs training again — it is
rejected with a message naming its version, not with a parse error.

The difference is the whole point of the format. Both models below are trained on the same 240 labels, one with
the counts and one with the counts stripped:

```
$ activedns markov-train -input hostnames-counts.txt -output counted.mc
$ awk '!/^#/ && NF==2 {print $2} !/^#/ && NF==1 {print}' hostnames-counts.txt > plain.txt
$ activedns markov-train -input plain.txt -output plain.mc
$ activedns generate -chain counted.mc -words -offline -limit 8 -q
www
mail
smtp
ns1
ns2
api
ftp
web
$ activedns generate -chain plain.mc -words -offline -limit 8 -q
dev
test
api
www
ns
web
app
s
```

Without counts the model ranks by how many distinct words share a spelling, which puts `dev` and `test` first
and a bare `s` in the top eight. With counts it ranks by what the input actually saw.

**A count changes probabilities and nothing else.** The sub-word merges, the numeric families and a context's own
support are all counts of distinct labels, so no single label, however frequent, can buy a sub-word, license a
pattern, or win the model's full trust in a context it is the only evidence for. `markov-inspect` prints the
`weight policy` a model was trained under, and a count is still not evidence that a name resolves — it is a fact
about the input file.

### How a candidate is built

One Markov chain runs over three kinds of token at once: single characters, sub-words learned from the data, and
numeric patterns such as `{N2}`. A pattern is one atomic token, keeps its width and keeps leading zeros, so
`{N2}` covers `00` to `99`. No word is built in — the vocabulary comes from the input. Trained on a list
containing `www-01`, `www-02`, `ftp-prod` and `api-test`, the model generates combinations that were never in
it, such as `www-prod` or `api-01`:

```
$ activedns markov-inspect -chain words.mc -text ftp-prod-04
tokens:               [ftp] [-] [prod] [-] [0] [4]
$ activedns markov-inspect -chain words.mc -text www-04
tokens:               [www] [-] {N2}
slots:                {N2}=04
```

Candidates come out in ascending cost from a uniform-cost search, so the output is exactly the top K by score.
A score is the cost of the cheapest way the model can spell that name. **It is not a probability that the host
exists**, and it is not the summed probability of every way to spell it. `-json` reports it as `cost`, with the
`model_id` and `rank_mode` that produced it.

A known zone is a condition, not a guess: only the new labels in front of it cost anything, so a long or unusual
zone name such as `customer-12341.example.com` does not push its candidates down the list.

Exact ranking has a price: the frontier grows with the number of candidates delivered, so no fixed
`-max-frontier` serves an unbounded `-limit`. Reaching `-max-frontier` or `-max-expanded` stops the run with an
explicit error naming how many candidates were delivered, the states held and processed per candidate that the
run reached, and what that rate implies for the `-limit` that was asked for:

```
$ activedns generate -chain words.mc -zone example.com -offline -limit 1000000000 > /dev/null
activedns: the frontier limit of 250000 was reached after 180891 candidates; the result is incomplete
activedns: at that point it held 1.4 and had processed 5.8 search states per candidate;
activedns: exact ranking needs a frontier that grows with -limit, so no fixed cap serves an unbounded one
activedns: at that rate -limit 1000000000 needs about -max-frontier 1400000000 -max-expanded 5800000000
activedns: (an estimate from one point, and a generous one: the rate falls as a run goes on)
```

The output up to that point is correct but incomplete; it is never quietly truncated and presented as the full
top K. If a number that large is what you want, a ranked search is the wrong tool — past a few hundred thousand
candidates the tail is the model spelling nearly arbitrary letter sequences, and a sampler or a restricted
grammar costs no memory per candidate.

### What the model cannot tell you

A plain wordlist is enough to build and test the algorithm, but it cannot say how common a label is across
organizations, which zones exist, or how names are spread through the DNS hierarchy. A model trained on single
labels has learned no hierarchy at all, and says so: `markov-inspect` reports its `corpus kind` and the unit its
support counts, and a dictionary model does not claim the `multi_label` capability.

`-subzones` now looks the zones up for itself, through the zone support in activedns-go 0.3.0. What it gets are
delegations known to the database, not every branch of the name space worth trying: names that exist without a
delegation of their own are a passive DNS question (`query '*.example.com'`), and no anchor source presents
those as zones.

### Tuning, and one measured result

`man activedns` documents every option. The defaults are development starting points, and `src/internal/eval`
holds the harness that measures them — a deterministic split by whole word, then coverage of the held back words
under the same candidate budget:

```
cd src && ACTIVEDNS_EVAL_WORDS=/path/to/words.txt go test -v -timeout 30m ./internal/eval
```

Measured on a 142 000 word English dictionary, the default `-vocab-size 2048` generalizes **worse** than no
sub-words at all — 10.8% of held back words within 100 000 candidates, against 12.5% for characters only. The
best setting on that corpus is `-vocab-size 128`, at 19.8%. With 2048 merges a typical English word becomes
about three tokens, so a context of three sees nearly the whole word and the model memorizes rather than
generalizes.

The default is left at 2048 because that measurement is from a language dictionary, not from DNS names, where
labels are short, reuse `www`, `api` and `prod` heavily, and contain digits. **If you are training on a word
list like this one, pass `-vocab-size 128`.** [MARKOV-REPORT.md](MARKOV-REPORT.md) has the full grid, the
benchmarks and what is not implemented yet.

## Install

Download the `.deb` for your architecture from the
[releases](https://github.com/activedns/activedns-cli/releases) and install it:

```
sudo apt install ./activedns_<version>_amd64.deb
```

To install with Go 1.26 or newer, clone the repository and install from the module in `src/`:

```
git clone https://github.com/activedns/activedns-cli
cd activedns-cli/src
go install ./cmd/activedns
```

The binary is written to `$(go env GOPATH)/bin`, usually `~/go/bin`. Add that directory to your `PATH` if it
is not there already:

```
export PATH="$PATH:$(go env GOPATH)/bin"
```

Because the module lives in `src/` rather than at the repository root, `go install` with a module path
(`...@latest`) does not work; use the clone above. Such a build reports its version as `dev`.

## Layout

```
src/                     Go module github.com/activedns/activedns-cli
  cmd/activedns/         main package: the activedns binary
  internal/cli/          commands and flag parsing
  internal/hostname/     the ASCII hostname profile: normalization, syntax, wire length
  internal/corpus/       training input; the seam a later DNS export plugs into
  internal/tokenizer/    typed tokens, numeric pattern families, protected BPE
  internal/model/        the trained model: n-grams, value distributions, format, training
  internal/generate/     the uniform-cost search over candidates
  internal/anchors/      starting points: the target and its known zones
  internal/eval/         the offline evaluation harness and ablations
  internal/modeltest/    hand written models for tests
  internal/version/      version information, set at link time
.goreleaser.yaml         binaries, tarballs and .deb packages (nfpm) for linux amd64/arm64/386/armv7
.github/workflows/       ci.yml: checks and a snapshot package; release.yml: publishes a tag
Makefile                 local build and checks
man/activedns.1          the manual page
debian/                  Debian source packaging (dh-golang), for Debian and Kali
LICENSE                  MIT
```

## Debian packaging

`debian/` builds the `activedns` package the way Debian and Kali do: from source, offline, with dh-golang. It
needs Go 1.26 and the SDK packaged as `golang-github-activedns-activedns-go-dev`, a source-only package that
exists only at build time. The release `.deb` files from GoReleaser are separate and need neither.

Things to keep in step:

- the `go` line in `src/go.mod` and `//go:debug default=go1.N` in `src/cmd/activedns/main.go`: dh-golang builds
  without go.mod, and the directive keeps the current TLS and X.509 defaults in that build
- `debian/changelog` gets an entry for each new upstream version

## Development

```
make check       gofmt, go vet, go test (offline)
make e2e         tests against the live API with the public token, about ten requests
make build       bin/activedns
make snapshot    the full release build into dist/, without a tag and without publishing
```

## Releasing

A release is a tag. Push `v<version>` (e.g. `v0.1.0`) and `.github/workflows/release.yml` runs the checks,
builds the binaries and `.deb` packages with GoReleaser, and attaches them with `SHA256SUMS` to a GitHub
release. A tag with a pre-release suffix (`v0.2.0-rc.1`) is marked as a pre-release. The version shown by
`activedns version` and in the package is the tag without the `v`.

```
git tag -a v0.1.0 -m "v0.1.0"
git push origin v0.1.0
```
