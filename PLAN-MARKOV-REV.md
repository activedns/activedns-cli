# PLAN-MARKOV-REV.md — tilpasning av PLAN-MARKOV.md til activedns-cli

Dato: 2026-10-18
Status: Revisjon/overbygg til [`PLAN-MARKOV.md`](PLAN-MARKOV.md). Dette dokumentet beskriver **endringene** som trengs for at planen skal passe det faktiske `activedns-cli`-repoet og den kommandosyntaksen prosjektet vil ha. Det erstatter ikke den opprinnelige planen.

## 0. Hvordan dette dokumentet leses

Les `PLAN-MARKOV.md` som den faglige spesifikasjonen: normalisering, hybridtokenisering, numeriske patterns, support-vektet Markov-modell, best-first-søk, ressursgrenser, modellformat, tester og faser. **Hele den algoritmiske kjernen (kapittel 5–11, 13, 15–19) gjelder uendret.**

Dette revisjonsdokumentet overstyrer den opprinnelige planen på tre punkter:

1. **CLI-kontrakten** — faktiske kommandonavn, flagg og filnavn prosjektet vil bruke (kapittel R1).
2. **Pakke- og filplassering** — den foreslåtte `internal/*`-strukturen mappet til det reelle `src/`-oppsettet (kapittel R2).
3. **Konvensjoner fra eksisterende kode** — flagparsing, feil, exitkoder, output, versjonering, bygg/release, tester (kapittel R3).

I tillegg konkretiserer kapittel R4 den senere `-subzones`-autodeteksjonen mot den **faktiske** ZoneDB-en i `activedns.net`-prosjektet, og kapittel R5 justerer fasene.

Der dette dokumentet og `PLAN-MARKOV.md` er uenige, gjelder dette dokumentet for CLI-overflate, navngiving og plassering. Der planen er taus, gjelder planen.

## R0. Faktisk tilstand i repoet (Fase 0-funn)

Kartlagt 2026-10-18. Dette er grunnlaget leveransen bygger på.

| Forhold | Faktisk verdi |
| --- | --- |
| Go-modul | `github.com/activedns/activedns-cli` |
| Go-versjon | `go 1.26` i `src/go.mod` (speilet i `//go:debug default=go1.26` i `src/cmd/activedns/main.go`) |
| SDK-avhengighet | `github.com/activedns/activedns-go v0.2.0` |
| Entrypoint | `src/cmd/activedns/main.go` → `cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)` |
| CLI-pakke | `src/internal/cli/` (`cli.go`, `const.go`, `query.go`, `output.go` + tester) |
| Kommandotre | **flatt**: `query`, `combined`, `version`/`help`. Ingen underkommando-nesting (`model train` finnes ikke) |
| Flagparsing | per kommando: `flag.NewFlagSet(name, flag.ContinueOnError)`, `fs.SetOutput(stderr)`, egen `fs.Usage` |
| Feiltype | `usageError{msg}` for kommandolinjefeil; SDK-feil har allerede `activedns: `-prefiks |
| Exitkoder | `exitOK=0`, `exitError=1`, `exitUsage=2` (`const.go`) |
| Avbrudd | `signal.NotifyContext` på `os.Interrupt`/`SIGTERM` i `main.go`; `ctx` tres gjennom |
| Versjon | `src/internal/version` (`Version`, `Commit`, `Date`), satt med `-ldflags -X` |
| Tester | tabell-drevne i `src/internal/cli/*_test.go`, **offline by default**; live-tester bak `//go:build e2e` i `e2e_test.go` |
| Bygg | `make build` → `src && go build ... ./cmd/activedns`; `make check` = `vet` + `test` + `gofmt -l` |
| Release | GoReleaser (`.goreleaser.yaml`): linux amd64/arm64/386/armv7, tar.gz + `.deb` (nfpm); tag `v<ver>` → `release.yml` |
| Debian | `debian/` (dh-golang), bygger uten go.mod; `man/activedns.1` installeres |

**SDK-begrensning (viktig for R4):** `activedns-go v0.2.0` eksponerer kun `Client.Query`, `Client.QueryCombined`, `Client.Next`, `Page`, `Record`. Det finnes **ingen** sone-/subzone-metoder i SDK-et i dag. Enhver nettverksbasert `-subzones` krever derfor enten en SDK-utvidelse eller et direkte HTTP-kall (se R4). Dette er ikke en blocker for første leveranse, som er helt offline.

**Konsekvens for planens kapittel 14:** planen forutsetter underkommandoen `model train`/`model inspect` og et posisjonelt domene (`generate example.com`). Begge avvikes bevisst her til fordel for flate kommandoer og `-zone`-flagget, jf. planens egen åpning for dette i kapittel 22 ("oppdatere dokumentasjonen dersom faktisk kommandonesting må avvike ... men ikke endre meningen eller pipe-egenskapene"). Pipe-egenskaper, offline-garanti og score-semantikk endres ikke.

## R1. Bindende CLI-kontrakt for dette prosjektet

Dette er den autoritative kommandooverflaten. Den erstatter planens kapittel 1 og 14 der de er konkrete om syntaks.

### R1.1 `markov-train` — tren en modell fra en ordbok

```bash
activedns markov-train -input wordlist.txt -output wordlist.mc \
  [-context 3] [-vocab-size 2048] \
  [-min-pair-support 2] [-min-pattern-support 2] \
  [-numeric-max-width 3] [-strict]
```

- Flat kommando `markov-train` (ikke `model train`). Matcher stilen til `query`/`combined`.
- `-input` leser en lokal UTF-8-fil, eller `-` for stdin (planens kapittel 4.1).
- `-output` skriver modellfila. **Prosjektets konvensjonelle endelse er `.mc`** ("markov chain"), f.eks. `wordlist.mc`.
- Aldri nettverk. `markov-train` konstruerer **ikke** en `activedns.Client`.
- Treningsstatistikk og forkastede linjer rapporteres til **stderr** (planens kapittel 4.1 pkt. 7, kapittel 14).
- Funksjonelt innhold: alt i planens kapittel 4–8 (normalisering, numeriske familier, beskyttet BPE, support-vektede n-gram, verdifordelinger). Lagrer en **komplett** modell, ikke bare tellere.

### R1.2 `generate` — strøm rangerte kandidater

```bash
# grunnformen brukeren ba om:
activedns generate -chain wordlist.mc -zone example.com

# med lokale undersoner (anchors):
activedns generate -chain wordlist.mc -zone example.com \
  -subzones -zones-file zones.txt -offline -limit 10000

# til fil:
activedns generate -chain wordlist.mc -zone example.com \
  -offline -limit 10000 -output candidates.txt

# bare relative etiketter/prefikser, uten domenesuffiks:
activedns generate -chain wordlist.mc -words -offline -limit 10000
```

Flaggkontrakt (erstatter planens `-model`/posisjonelt domene):

| Flagg | Betydning |
| --- | --- |
| `-chain path` | Lokal modellfil (planens `-model`). Peker på en konkret `.mc` og slår av automatisk modelloppslag. **Påkrevd.** |
| `-zone name` | Måldomenet (planens posisjonelle `example.com`, nå et **flagg**). Påkrevd med mindre `-words` brukes. |
| `-subzones` | Aktiver innhenting av kjente etterkommersoner som anchors. Valgfri. Inkluderer alltid `-zone` selv som startpunkt. |
| `-zones-file path` | Lokal fil med kjente undersoner (anchor-provider). |
| `-offline` | Forbyr alle nettverkskall. Testbar: en test skal feile ved ethvert nettverksforsøk (planens kapittel 22). |
| `-limit n` | Maks **unike** utskrevne kandidater **totalt** på tvers av alle anchors (standard 10 000). |
| `-output path` | Skriv til fil (atomisk rename), ellers stdout. |
| `-words` | Generer relative etiketter uten domenesuffiks. Kombineres ikke med `-subzones`/`-zone` i første versjon. |
| `-exclude path` | Filtrer bort allerede kjente fullnavn; filtrerte navn teller ikke mot `-limit`. |
| `-json` | Én JSON-post per kandidat: `hostname`, `anchor`, `cost`, `model_id`, `rank_mode`. |

Resultateksempel: `activedns generate -chain wordlist.mc -zone example.com` skriver `abc.example.com`, `www.example.com`, … — én FQDN per linje, uten avsluttende punktum, uten banner, i stigende score-rekkefølge (planens kapittel 9–11). Stdout er ren resultatdata; status/feil/fremdrift går til stderr.

`-subzones` i første leveranse:

- Uten `-subzones`: bare `-zone` som anchor.
- Med `-subzones -zones-file path`: filprovider + root (planens kapittel 12.2).
- Med `-subzones` **uten** fil og med `-offline`: tydelig feil, ingen nettverk, ingen stille fallback til root.
- Med `-subzones` uten fil og **uten** `-offline`: feil "ZoneDB-provider ikke implementert" inntil R4-adapteren finnes. **Ikke** returner hardkodede soner som suksess.

Automatisk subzone-deteksjon (test.example.com osv. hentet fra `activedns.net`) er **senere arbeid**, se R4 og R5 (Fase 6).

### R1.3 `markov-inspect` — inspiser en lagret modell

```bash
activedns markov-inspect -chain wordlist.mc
activedns markov-inspect -chain wordlist.mc -text ftp-prod-04
```

Planens `model inspect`, flatet ut og med `-chain` i stedet for `-model`. Innhold uendret fra planens kapittel 14: formatversjon, datakildetype, support-enhet, inputantall, vokabular, n-gramtellinger, pattern-familier, konfig, modellfingeravtrykk; `-text` viser tokenisering, slots og eventuell `canonical_path_cost`. Krever ikke tilgang til den opprinnelige ordboken.

> Kommandonavnet `markov-inspect` er et forslag valgt for `markov-`-prefiks-konsistens med `markov-train`. Alternativ: `generate -inspect`. Juster ved implementering hvis ønskelig; funksjonen er den samme.

### R1.4 `zones` — vis kjente etterkommersoner (demo/senere)

```bash
activedns zones -zone example.com -zones-file zones.txt -offline
```

Planens kapittel 12.2/14. I første leveranse bruker `zones` `-zones-file` som demonstrasjon. Uten lokal kilde og uten produksjonsadapter: tydelig feil om at ZoneDB-provider ikke er konfigurert/implementert.

### R1.5 Oppsummert: endringer mot planen

| Planen (`PLAN-MARKOV.md`) | Dette prosjektet |
| --- | --- |
| `model train` (nested) | `markov-train` (flat) |
| `model inspect` (nested) | `markov-inspect` (flat) |
| `-model local.adns.json.gz` | `-chain wordlist.mc` |
| `generate example.com` (posisjonelt) | `generate -zone example.com` (flagg) |
| Modellendelse `.adns.json.gz` | `.mc` (samme versjonerte, evt. gzip'a JSON-format internt) |

Modellens **format** er uendret fra planens kapittel 15 (versjonert JSON, deterministisk, evt. gzip med nullstilt header-timestamp). Endelsen `.mc` er kun et prosjektnavn; formatet detekteres/valideres fra innhold + `format_version`, ikke fra endelsen. `model_id`/fingeravtrykk som i planen.

Alt annet i planens CLI-kontrakt (kapittel 14) beholdes: `-strict`, stabil seed ved utvalg, `-words`-semantikk, `-exclude`-normalisering, debug-JSON-feltnavn (`cost`/`model_score`, ikke `existence_probability`), ingen TODO-stubber i `--help`.

## R2. Pakke- og filplassering i `src/`

Planens kapittel 3 foreslår `cmd/` og `internal/*`. Mappet til dette repoet (alt under `src/`):

```text
src/cmd/activedns/            finnes; uendret (kun evt. nye imports via cli-pakken)
src/internal/cli/             nye kommandofiler ved siden av query.go:
  markov.go                     runMarkovTrain, runMarkovInspect
  generate.go                   runGenerate (+ -words, -subzones-oppkobling)
  zones.go                      runZones
  (cli.go)                      utvid switch + usage-tekst (se R3.1)
src/internal/model/           modelltyper, score, serialisering, load-validering
src/internal/tokenizer/       beskyttet BPE, kanonisk EncodeLabel
src/internal/pattern/         numeriske mønstre og verdifordelinger
src/internal/corpus/          ordbokparser (+ senere scoped-adapter)
src/internal/generate/        heap, cursors, grenser, output (ren kjerne, ingen CLI)
src/internal/anchors/         filprovider (+ senere ZoneDB-provider, R4)
src/internal/hostname/        normalisering, syntaks, wire-lengde
```

Retningslinjer:

- **Kommando-wiring hører hjemme i `src/internal/cli/`**, én fil per kommandogruppe, hver med en `run<Cmd>(ctx, args, stdout, stderr) error` som følger mønsteret i `query.go` (egen `FlagSet`, `usageError`, `out.print`-lignende streaming). Kjernepakkene (`generate`, `model`, …) skal **ikke** importere `cli` eller kjenne flagg.
- Slå gjerne sammen små pakker (f.eks. `pattern` inn i `model`) hvis det passer bedre; unngå sirkulære avhengigheter. Planens kapittel 3 åpner for dette.
- Testfixtures legges under pakkens egen `testdata/`, f.eks. `src/internal/cli/testdata/words.txt` og `.../zones.txt` (planens kapittel 22). Ingen nedlasting i tester.
- `internal/modelcache/` (planens cache/`model update`) er Fase 6 og opprettes ikke nå.

## R3. Konvensjoner som må følges fra eksisterende kode

### R3.1 Dispatch og usage

Legg nye cases i switch-en i `src/internal/cli/cli.go` ved siden av `query`/`combined`:

```go
case "markov-train":
    err = runMarkovTrain(ctx, rest, stdout, stderr)
case "generate":
    err = runGenerate(ctx, rest, stdout, stderr)
case "markov-inspect":
    err = runMarkovInspect(ctx, rest, stdout, stderr)
case "zones":
    err = runZones(ctx, rest, stdout, stderr)
```

Utvid `usage`-konstanten med de nye kommandoene. Behold eksisterende linjer uendret. Feilhåndteringen i `Run` (ErrHelp → OK, `usageError` → exitUsage, ellers exitError) gjelder automatisk når kommandoene returnerer riktige feiltyper.

### R3.2 Flagg, feil og exitkoder

- Bruk `flag.NewFlagSet(cmd, flag.ContinueOnError)`, `fs.SetOutput(stderr)`, egendefinert `fs.Usage`. Returner `flag.ErrHelp` uendret ved `-h`.
- Kommandolinjefeil (manglende `-chain`, `-zone` kreves uten `-words`, ugyldig kombinasjon `-words`+`-subzones`, osv.) returneres som `usageError{...}` → exitkode 2.
- Ressurs-/IO-/modellfeil returneres som vanlig `error` → exitkode 1. Følg planens kapittel 13: `max_frontier`/`max_expanded` gir eksplisitt ressursfeil med antall leverte kandidater.
- **Flagg etter kommandonavnet**, som i planens kapittel 14. `flag` krever at flagg kommer før eventuelle posisjonelle argumenter; siden `generate` nå bruker `-zone` i stedet for et posisjonelt domene, unngås interspersed-problemet helt. Test formen eksplisitt.

### R3.3 Output og nettverk

- Ren resultatdata til stdout; alt annet til stderr (planens "bindende beslutninger"). Bruk `bufio.Writer` med periodisk flush, som `output.print` allerede gjør. Kontroller write-/flush-feil.
- Lukket pipe (EPIPE) behandles som ordinært avbrudd uten panic/stacktrace og uten videre nettverk (planens kapittel 13).
- `-output`: skriv til midlertidig fil i samme mappe, atomisk rename ved suksess.
- **Offline-garanti:** `markov-train`, `markov-inspect` og `generate` uten nettverksbasert `-subzones` skal aldri kalle `newClient()`. Kun en fremtidig nettverks-`-subzones` (R4) oppretter en klient, og `-offline` må da gi feil før noe nettverk skjer.

### R3.4 Versjon, bygg, release

- Ingen endring i `src/internal/version` eller ldflags-oppsettet.
- Ingen nye tunge avhengigheter for offline-kjernen (planens "ingen Python/GPU/LLM"). `golang.org/x/net/publicsuffix` (planens R12) trengs først i Fase 6; ikke legg den til nå.
- GoReleaser/nfpm/`debian/` trenger ingen endringer for å få med de nye kommandoene — samme binær. **Oppdater likevel:**
  - `man/activedns.1` med `markov-train`, `generate`, `markov-inspect`, `zones`.
  - `README.md` med offline-demoen (R5 / planens kapittel 22).
  - `debian/changelog` ved ny upstream-versjon (README "Things to keep in step").
- Determinisme i release-tester: modell-roundtrip må gi identiske bytes; nullstill gzip-header-timestamp og -filnavn (planens kapittel 15 "Reproduserbar bygging").

### R3.5 Tester

- Nye enhets- og CLI-tester er **offline** og tabell-drevne, i stil med `cli_test.go`/`output_test.go`. Legg dem i de respektive pakkene.
- En egen test skal verifisere at `-offline` + `-subzones` gjør **null** nettverkskall (planens kapittel 16.8/22) — f.eks. ved å injisere en provider/klient som feiler ved bruk, eller en `http.RoundTripper` som `t.Fatal`-er.
- Behold og kjør eksisterende `query`/`combined`-tester grønne; `make check` og `make e2e` skal fungere uendret.
- Den uttømmende top-K-oraklet (planens kapittel 16.5) er den viktigste korrekthetstesten og skal med.

## R4. Senere: automatisk `-subzones` mot den faktiske ZoneDB-en

Dette er **Fase 6-arbeid** (R5). Her er den reelle kontrakten slik at adapteren kan bygges uten å dikte opp et endepunkt (planens kapittel 20.1 krever nettopp dette).

### R4.1 Hva `activedns.net` faktisk tilbyr

ZoneDB i søsterprosjektet `activedns.net` har et offentlig API som allerede svarer på sonespørsmål:

```text
GET /api/public/zone?name=<name>
    → sonen navnet ligger i (zoneinfo.Zone), med bl.a. et Children-tall
      (antall soner denne delegerer).

GET /api/public/zones?by=children&value=<zone>&limit=<n>&cursor=<c>
    → en side med sonene <zone> delegerer (zoneinfo.ByChildren),
      som zoneinfo.ZoneList: { zones[], count, next_cursor, has_more }.
```

`by=children` = "de zonene en sone delegerer" (NS-delegeringer) — altså planens "kjente etterkommersoner". Paginering er `cursor`/`next_cursor`/`has_more`, samme form som søkene i `activedns-go`.

To mulige anchor-kilder, begge bak den samme `AnchorProvider`-abstraksjonen (planens kapittel 12.1):

1. **Delegerte barnesoner** via `/api/public/zones?by=children` — ekte delegeringer (f.eks. `dev.example.com`, `customer-12341.example.com`).
2. **Observerte undernavn** via det eksisterende passive-DNS-wildcardsøket `*.example.com` (`activedns-go Client.Query`, allerede i CLI-et) — navn som `test.example.com` som er sett i DNS, men ikke nødvendigvis en egen delegert sone.

Begrepsmessig skille (planens kapittel 2, 12.1): en **delegert sone** og et **observert undernavn** er ikke det samme. Autodeteksjonen skal merke kilden (`Anchor.Source`) og ikke presentere observerte navn som delegeringer. Brukerens eksempel "test.example.com" vil typisk komme fra kilde 2, mens kilde 1 gir faktiske delegeringer.

### R4.2 SDK-gap

`activedns-go v0.2.0` har **ingen** sone-metoder. Autodeteksjon krever ett av:

- En SDK-utvidelse, f.eks. `Client.Zones(ctx, root, by, opts...) (*ZonePage, error)` og `Client.Zone(ctx, name)`, speilet på `/api/public/zone(s)`. Foretrukket: holder CLI-et fri for HTTP-detaljer, som i dag.
- Eventuelt et internt, minimalt HTTP-kall i `internal/anchors` hvis SDK-utvidelse ikke er ønskelig på kort sikt.

Uansett: planens kapittel 20.1-krav gjelder (timeout, kansellering, begrensede retries, paginering med deteksjon av gjentatt cursor, domenegrensevalidering, dedup, maks antall anchors med eksplisitt trunkeringsstatus, forskjell på tomt resultat / nettverksfeil / ufullstendig datasett). `-offline` må slå ut før ethvert kall. Ingen ny obligatorisk API-token (CLI-et har allerede en innebygd public token i `const.go`).

### R4.3 Anchor-grensesnitt (uendret fra planen)

```go
type Anchor struct {
    Name   string
    Source string // "zone-file", "zonedb-children", "observed-wildcard"
}

type AnchorProvider interface {
    Descendants(ctx context.Context, root string) ([]Anchor, error)
}
```

Filprovideren (Fase 4) og ZoneDB-/wildcard-provideren (Fase 6) implementerer samme grensesnitt. `generate -subzones` velger provider ut fra flagg og `-offline`: fil hvis `-zones-file`, ellers ZoneDB/wildcard hvis nett er tillatt, ellers feil. Validér at hver anchor er en ekte etterkommer av `-zone` på DNS-etikettgrense (ikke `strings.HasSuffix`), planens kapittel 12.1.

## R5. Justerte faser og leveranser

Planens kapittel 21 beholdes. Endringer:

- **Fase 0** — erstattet av kapittel R0 her (kartlagt). Resterende Fase 0-leveranse: opprett de nye kommandonodene i `cli.go`-switchen (de kan feile med "ikke implementert ennå" inntil kjernen finnes) og fixturefilene under `testdata/`, uten å røre `query`/`combined`.
- **Fase 1–3** — uendret faglig (planens kapittel 21). Bruk navnene fra R1: `markov-train`, `generate`, `markov-inspect`, `-chain`, `-zone`, `.mc`.
- **Fase 4** — filbasert anchor-provider + `zones -zone ... -zones-file ...` + `generate -subzones -zones-file ... -offline`. Global kø, target-containment, dedup på tvers av anchors. Eksplisitt feil for manglende produksjonsprovider.
- **Fase 5** — evaluering, README/man-oppdatering, grønne tester, offline-demo kjørbar fra README. **Dette er grensen for første leveranse.**
- **Fase 6** — automatisk `-subzones` mot ZoneDB/wildcard (R4): SDK-utvidelse eller intern HTTP-adapter, paginering, offline-respekt. Her kommer "automatisk deteksjon av test.example.com".
- **Fase 7** — hierarkisk trening (planens kapittel 19), uendret.

### Akseptanseflyt (R1-syntaks)

```bash
activedns markov-train -input testdata/words.txt -output /tmp/wordlist.mc \
  -context 3 -vocab-size 128 -numeric-max-width 3

activedns markov-inspect -chain /tmp/wordlist.mc

activedns generate -chain /tmp/wordlist.mc -zone example.com \
  -subzones -zones-file testdata/zones.txt -offline -limit 100 \
  -output /tmp/candidates.txt

activedns generate -chain /tmp/wordlist.mc -words -offline -limit 100
```

Akseptansesjekken i planens kapittel 22 gjelder punkt for punkt, med `-chain`/`-zone`/`.mc` i stedet for `-model`/posisjonelt domene/`.adns.json.gz`. I tillegg:

- [ ] De nye kommandoene er flate og wiret inn i `cli.go`-switchen; `query`/`combined`/`version`/`help` er uendret.
- [ ] `make check` (vet + test + gofmt) og `make e2e` er grønne.
- [ ] `man/activedns.1` og `README.md` dokumenterer de nye kommandoene.
- [ ] Ingen nettverksavhengighet i `markov-train`/`generate -offline`; `-offline` + `-subzones` verifisert med en test som feiler ved ethvert nettverksforsøk.
- [ ] Automatisk subzone-deteksjon er tydelig merket som Fase 6 og ikke presentert som ferdig.

## R6. Bevisste avvik fra `PLAN-MARKOV.md`

1. **Flate kommandoer** (`markov-train`, `markov-inspect`, `generate`, `zones`) i stedet for `model`-undertre. Grunn: repoet har et flatt kommandotre uten en underkommando-dispatcher; planens kapittel 22 tillater eksplisitt å tilpasse nestingen.
2. **`-zone <navn>` som flagg** i stedet for posisjonelt domene. Grunn: brukerens kontrakt, og det fjerner `flag`-pakkens interspersed-begrensning helt. Pipe-egenskaper og mening er uendret.
3. **`-chain` og `.mc`** i stedet for `-model` og `.adns.json.gz`. Grunn: brukerens kontrakt. Internt modellformat (versjonert JSON, evt. gzip) er uendret fra planens kapittel 15.
4. **Automatisk `-subzones`** forankret i den faktiske `activedns.net`-ZoneDB-en (`/api/public/zones?by=children`) og det eksisterende wildcardsøket, med merket kilde — ikke et oppdiktet endepunkt. Grunn: planens kapittel 20.1 krever reell API-kontrakt.

Alt annet — algoritmer, score-semantikk, best-first-søk, ressursgrenser, modellformat, determinisme, test-oracle og "feller å unngå" (planens kapittel 23) — gjelder uendret.
