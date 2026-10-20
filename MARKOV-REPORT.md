# MARKOV-REPORT.md — implementerings- og evalueringsrapport

Dato: 2026-10-18, oppdatert 2026-10-19 (kapittel 10)
Branch: `markov-impl`
Gjelder: [`PLAN-MARKOV.md`](PLAN-MARKOV.md) med overbygget [`PLAN-MARKOV-REV.md`](PLAN-MARKOV-REV.md)

Dette er rapporten planens kapittel 24 ber om. Alle tall nedenfor er faktisk målt
på denne maskinen, ikke anslått.

## 1. Hvilke faser er ferdige

| Fase | Status |
| --- | --- |
| 0 — kartlegging, kommandonoder, fixtures | Ferdig |
| 1 — korrekt liten genereringskjerne, uttømmende orakel | Ferdig |
| 2 — ordboktrening, beskyttet BPE, numeriske patterns | Ferdig |
| 3 — lagret modellformat, late pattern-cursors, ressursgrenser | Ferdig |
| 4 — filbasert anchor-provider, global kø, `zones` | Ferdig |
| 5 — evaluering, dokumentasjon, grønne tester, README-demo | Ferdig |
| 6 — automatisk `-subzones` mot ZoneDB/wildcard | **Delvis**: delegerte barnesoner er implementert, observerte undernavn ikke |
| 7 — hierarkisk trening | **Ikke implementert** |

Fase 0–5 var oppdraget, og det er levert. Fase 7 er ikke begynt, og ingen del av den
er lagt inn som en stubbe som ser ferdig ut. Se kapittel 7.

To ting er lagt til etter at fase 0–5 var levert, på forespørsel:

- vektet treningsinput (`<antall> <ord>`), kapittel 10;
- halve fase 6 — `-subzones` henter nå delegerte barnesoner selv, via sonestøtten i
  `activedns-go v0.3.0`, og `zones <domene>` er blitt et oppslag mot sonebasen.
  Kapittel 11. Den andre anchor-kilden i R4.1, observerte undernavn fra
  wildcardsøket, er fortsatt ikke implementert — og det er et bevisst valg, ikke en
  mangel: observerte navn er `query '*.example.com'`, ikke soner.

## 2. Kommandoer

Fire nye flate kommandoer, wiret inn i switchen i `src/internal/cli/cli.go` ved siden
av `query`/`combined`. `query`, `combined`, `version` og `help` er uendret.

```bash
activedns markov-train   -input <wordlist> -output <model.mc> [opsjoner]
activedns generate       -chain <model.mc> -zone <domene> [opsjoner]
activedns markov-inspect -chain <model.mc> [-text <label>]
activedns zones          [opsjoner] <domene>
```

Offline-demoen, kjørbar ord for ord fra README:

```bash
activedns markov-train -input words.txt -output words.mc
activedns markov-inspect -chain words.mc
activedns markov-inspect -chain words.mc -text www-04
activedns generate -chain words.mc -zone example.com -offline -limit 10000
activedns generate -chain words.mc -words -offline -limit 1000

printf 'dev.example.com\nprod.eu.example.com\ncustomer-12341.example.com\n' > zones.txt
activedns zones -zones-file zones.txt -offline example.com
activedns generate -chain words.mc -zone example.com \
  -subzones -zones-file zones.txt -offline -limit 10000 -output candidates.txt
```

Hele README-flyten er kjørt gjennom på en tom katalog med bare `words.txt` til stede,
og alle kommandoene gjør det de står oppført som. `zones` tar nå domenet som argument
og spør sonebasen når ingen lokal fil er gitt; se kapittel 11.

## 3. Pakker

```text
src/internal/hostname/   ASCII-vertsnavnprofilen: normalisering, syntaks, wirelengde
src/internal/corpus/     treningsinput; sømmen en senere DNS-eksport kobles på i
src/internal/tokenizer/  typede tokens, numeriske pattern-familier, beskyttet BPE
src/internal/model/      modelltyper, sannsynligheter, trening, serialisering
src/internal/generate/   uniform-cost-søket
src/internal/anchors/    startpunkter: måldomenet, en lokal sonefil og sonebasens delegeringer
src/internal/eval/       offline evalueringsharness og ablasjoner
src/internal/modeltest/  håndskrevne modeller for tester
src/internal/cli/        markov.go, generate.go, zones.go, pipe.go + tester og testdata/
```

Planens `internal/pattern/` er slått sammen inn i `tokenizer/`: familieanalysen er en
del av segmenteringen, og planens kapittel 3 åpner for sammenslåing. `internal/modelcache/`
er ikke opprettet (fase 6).

## 4. Tester som er kjørt, og resultatet

`make check` (go vet med e2e-tagg, go test, gofmt) er grønn:

```text
ok  github.com/activedns/activedns-cli/internal/anchors    0.004s
ok  github.com/activedns/activedns-cli/internal/cli        0.071s
ok  github.com/activedns/activedns-cli/internal/corpus     0.002s
ok  github.com/activedns/activedns-cli/internal/eval       0.284s
ok  github.com/activedns/activedns-cli/internal/generate   5.358s
ok  github.com/activedns/activedns-cli/internal/hostname   0.002s
ok  github.com/activedns/activedns-cli/internal/model      0.079s
ok  github.com/activedns/activedns-cli/internal/tokenizer  0.003s
```

Alt er offline og tabell-drevet. `make e2e` er uendret og berører ikke de nye
kommandoene.

De testene som faktisk bærer korrektheten:

- **Uttømmende top-K-orakel** (`internal/generate/oracle_test.go`). En uavhengig
  rekursiv enumerering av *alle* gyldige stier, skrevet separat fra produksjonssøket,
  sammenlignet mot generatoren for ti modell- og opsjonskombinasjoner og flere
  K-verdier: numeriske patterns late og eager, under domene, flere anchors,
  alternative tokenstier til samme streng, ekskluderte kandidater, lengdepruning,
  og en faktisk trent modell med én, to og tre tokens per etikett. Ved full
  enumerering må navnemengdene være identiske.
- **Planens regneeksempel** (kapittel 16.5) som egen test: `ftp` 0.30, `api` 0.30,
  `www` 0.28, `www0`–`www9` 0.012. `www` har den beste første overgangen men er ikke
  den beste kandidaten, så testen fanger både glemt sluttkostnad og for tidlig utskrift.
- **Visited-sett-regresjonen** (kapittel 16.6): to forskjellige prefikser som ender i
  samme Markov-historikk må begge gi kandidater.
- **Beste-sti-semantikk**: `ftp` nåbar både som `[ftp]` og `[f][t][p]` skrives én gang,
  med den billigste stiens kostnad, og testen sjekker eksplisitt at kostnaden *ikke*
  er den summerte vekten av begge stiene.
- **Lazy fordeling mot referanse**: generatorens kompakte fordeling enumereres helt og
  sammenlignes token for token og vekt for vekt mot `FullDist` for hver kontekst i en
  trent modell.
- **Fordelingene summerer til 1** før grammatikk- og lengdefiltrering, for hver kontekst,
  inkludert tom historikk; ingen NaN, uendelig eller negativ vekt.
- **Offline-garantien**: en test erstatter både klientkonstruktøren og
  `http.DefaultTransport` med noe som feiler testen ved bruk, og kjører
  `markov-train`, `markov-inspect`, `generate` (med og uten `-offline`),
  `generate -subzones -zones-file ... -offline` og `zones`. Null nettverksforsøk.
- **Determinisme**: samme ordbok gir byte-identisk modellfil på tvers av kjøringer,
  omstokket input gir samme modell-ID, og samme modell gir samme kandidatsekvens.
- **Ressursgrenser**: `-max-frontier`/`-max-expanded` gir en eksplisitt `LimitError`
  som oppgir hvor mange kandidater som ble levert, og en halvferdig `-output`-fil
  erstatter ikke en komplett tidligere fil.
- **Modellvalidering**: 22 varianter av ødelagt modellfil avvises med melding —
  ukjent formatversjon, ukjent model kind, ukjent capability, ukjent token-type,
  bredde 0 og over maksimum, overgang til `<bos>`, overgang uten kontekst-støtte,
  null støtte, kontekst lengre enn konfigurasjonen, negativ og ikke-numerisk
  smoothing-parameter, epsilon over 1, pattern-verdi med feil bredde eller
  ikke-desimal, merge uten token, familie uten generalisert slot, ukjent felt,
  korrupt og avkuttet JSON og gzip.
- **Lukket pipe**: EPIPE gir exit 0 uten melding og uten stacktrace. Verifisert både
  med en writer som returnerer EPIPE og med den faktiske binæren mot `head`, der
  skallet rapporterer 141 (SIGPIPE) uten støy — samme oppførsel som `yes | head`.

## 5. Målinger

Maskin: Intel Core i7-8700 (6 kjerner, 12 tråder, 3.20 GHz), 62 GiB RAM, Linux 6.8,
Go 1.27.2, `CGO_ENABLED=0 -trimpath`.

Korpus: `words.txt` i repoet, 166 817 linjer, 144 683 brukbare, **142 327 unike
etiketter**. 22 134 linjer forkastet, alle med tegn utenfor `a-z0-9-` (apostrofer i
engelske genitivsformer). Dette er en engelsk språkordbok — den inneholder **ingen
siffer**, noe som er avgjørende for tolkningen i kapittel 6.

Konfigurasjon: `-context 3 -vocab-size 2048 -numeric-max-width 3` (standardverdiene).

| Operasjon | Tid | Topp RSS | Størrelse |
| --- | --- | --- | --- |
| `markov-train` på 142 327 etiketter | 9.45 s | 429 MB | 3 480 729 B (3.3 MiB) |
| `markov-inspect` (ren innlesing) | 0.96 s | 185 MB | — |
| `generate -limit 1` | 1.37 s | 252 MB | 21 359 noder, heap 10 679 |
| `generate -limit 10000` | 2.92 s | 569 MB | 153 580 noder, heap 61 792 |
| `generate -limit 100000` | 5.45 s | 1 223 MB | 598 746 noder, heap 149 374 |

Modellen har 338 157 kontekster og 719 997 overganger. Rundt 1 s av `generate`-tiden
er modellinnlesing; resten er søket.

På den lille syntetiske fixturen (20 etiketter), via `go test -bench`:

```text
BenchmarkGenerate/limit=100-12       563 µs/op
BenchmarkGenerate/limit=10000-12      66 ms/op
```

Dette er ikke ytelsesgarantier. Minnebruken følger frontieren, som er prisen for
eksakt top-K: standardgrensen `-max-frontier 250000` er det som holder den i sjakk,
og den slår inn med en eksplisitt feil, ikke med stille avkorting.

## 6. Evaluering: hva ordboktesten viser — og ett funn som går mot planens antakelse

Harnessen ligger i `src/internal/eval` og kjøres slik:

```bash
cd src && ACTIVEDNS_EVAL_WORDS=/abs/path/words.txt go test -v -timeout 30m ./internal/eval
```

Korpuset deles deterministisk på *hele ord* etter en stabil hash av ordet selv:
85 101 trening, 28 652 utvikling, 28 574 holdt tilbake til en sluttest som ikke er
brukt til noe her. Et tilbakeholdt ord finnes altså ikke i treningslisten i det hele
tatt. Tokenizer, familieregler og frekvenser er trent bare på treningsdelen.

### 6.1 Ablasjonene (planens kapittel 17.2), samme kandidatbudsjett

```text
ablation                      tokens  merges families model KiB   train s  cov@1000 cov@10000 cov@100000  expanded  heap max     gen s
A characters only                 41       0        0    1259.1      0.55     0.42%     2.73%    12.48%   1362958    531474      1.75
B characters and sub-words      2089    2048        0   18522.1      3.11     0.19%     0.87%    10.78%    583328    141665      3.81
C and numeric patterns          2089    2048        0   18522.1      3.13     0.19%     0.87%    10.78%    583328    141665      3.77
D context 2                     2089    2048        0    7026.6      2.07     0.32%     1.66%    13.17%    624430    162216      3.31
D context 4                     2089    2048        0   32716.0      4.59     0.07%     0.41%     9.03%    570214    135108      4.05
```

To ting her er verdt å lese nøye:

- **B og C er identiske, ned til siste node.** `words.txt` har ingen siffer, så
  familieanalysen finner 0 familier og pattern-laget er helt inaktivt. Jeg har derfor
  **ingen måling som viser at det numeriske laget er til nytte på reelle data**. Det er
  testet funksjonelt på den syntetiske fixturen (`www-01`/`www-02` → `www-{N2}`,
  `mail1`/`mail2` → `mail{N1}`, ledende nuller bevart, 100 verdier for `{N2}`), men
  funksjonell korrekthet er ikke nytteverdi.
- **Med `-vocab-size 2048` er delordmodellen dårligere enn ren tegnmodell**:
  10.78 % mot 12.48 % dekning ved 100 000 kandidater. Planens foreslåtte
  utviklingsdefault er altså målbart dårligere enn baselinen på det eneste korpuset
  jeg har kunnet måle på.

### 6.2 Vokabulargrid — delordlaget lønner seg, men mye tidligere enn 2048

```text
ablation                      tokens  merges families model KiB   train s cov@10000 cov@100000  expanded  heap max     gen s
vocab 0 context 2                 41       0        0     172.3      0.34     2.47%     9.25%   1589680    644739      1.69
vocab 0 context 3                 41       0        0    1259.1      0.53     2.73%    12.48%   1362958    531474      1.83
vocab 128 context 2              169     128        0    2023.0      1.24     3.09%    15.94%    889684    294843      1.70
vocab 128 context 3              169     128        0    8576.2      1.82     2.40%    19.79%    802742    251372      5.84
vocab 512 context 2              553     512        0    4210.5      1.55     2.64%    16.24%    732570    216286      3.72
vocab 512 context 3              553     512        0   13537.7      2.33     1.42%    15.28%    662828    181415      5.80
vocab 2048 context 2            2089    2048        0    7026.6      2.10     1.66%    13.17%    624430    162216      3.25
vocab 2048 context 3            2089    2048        0   18522.1      3.13     0.87%    10.78%    583328    141665      3.95
vocab 8192 context 2            8233    8192        0    9856.7      2.40     1.13%     9.27%    551606    125804      1.69
vocab 8192 context 3            8233    8192        0   22668.8      3.67     0.44%     7.32%    534970    117486      1.98
```

Beste konfigurasjon: **`-vocab-size 128 -context 3`, 19.79 %** mot tegnbaselinens
12.48 % — altså ca. 1.6× bedre dekning ved samme kandidatbudsjett. Delordlaget
*gjør* nytte for seg; budsjettet på 2048 er bare for stort for dette korpuset.
Dekningen faller monotont fra 128 og oppover, og ved 8192 er den under baselinen.

Tolkningen er den vanlige for en n-grammodell: med 2048 merger blir et typisk
engelsk ord ~3 tokens, og med `-context 3` ser modellen da nesten hele ordet. Den
blir en memorerer av treningsordene i stedet for en generalisator. Færre merger gir
kortere tokens, slik at konteksten dekker en mindre del av ordet og modellen må
generalisere.

**Jeg har ikke endret standardverdien.** `-vocab-size` står fortsatt på planens 2048.
Grunnen er at planen krever at et endret produksjonsdefault skal begrunnes med
målinger, og målingene mine er fra en engelsk språkordbok — ikke fra DNS-navn, som er
måldataene. DNS-etiketter er korte, gjenbruker `www`/`api`/`prod` tungt og inneholder
siffer; et større vokabular kan godt være riktig der. Min anbefaling er derfor:
**kjør gridet på nytt når det finnes et DNS-korpus, og sett defaulten da.** Inntil det
bør den som trener på en språkordbok bruke `-vocab-size 128`.

### 6.3 Hva denne evalueringen ikke er

En fullstendig deduplisert ordbok delt på hele ord gir en treningsliste som per
definisjon ikke inneholder de tilbakeholdte ordene. At generatoren finner noen av dem
mens en ren treningsliste finner null, er **ikke** dokumentasjon på bedre
DNS-bruteforce. Dette er en utviklingstest av generalisering. En ordbok kan ikke si
hvor vanlig en etikett er på tvers av organisasjoner, hvilke soner som finnes, eller
hvordan navn fordeler seg i DNS-hierarkiet.

Planens kapittel 17.3-skille er heller ikke testet: jeg har bare målt splitt på hele
ord, ikke familie-splitt mot variantutfylling, siden korpuset ikke har familier.

## 7. Kjente begrensninger og gjenstående arbeid

Ingenting her er implementert, og ingenting av det er presentert som ferdig i
`--help`, man-siden eller README.

1. **Observerte undernavn er ikke en anchor-kilde.** Den andre kilden i R4.1 —
   navn sett i passiv DNS under domenet — er ikke implementert.
   `anchors.SourceObservedWildcard` er fortsatt bare en konstant som ingen provider
   setter. Grunnen er begrepsskillet i planens kapittel 2: et observert navn er ikke
   en delegert sone, og det spørsmålet har allerede en kommando
   (`query '*.example.com'`). Den dagen det blir en anchor-kilde, må den merkes med
   sin egen `Source` og ikke blandes inn i `zonedb-children`.
2. **Hvor dypt oppslaget ser.** `by=children` gir sonene et domene delegerer
   direkte. En sone to nivåer ned er barn av sin egen forelder, og kommer ikke med.
   Det er ikke rekursivt, og `zones`/`-subzones` later ikke som noe annet.
3. **Hierarkisk generering er av.** En ordbokmodell får ikke `multi_label`-capability,
   og `generate` feiler med en forklarende melding hvis noe ber om mer enn én ny
   etikett. Søket og `max_depth` er skrevet for flere nivåer (etikettene settes sammen
   i riktig rekkefølge, ytterste sist generert), men ingen CLI-flagg eksponerer det og
   ingen modell kan slå det på.
4. **`model update`, modellmanifest og cache finnes ikke** (planens kapittel 20.2).
   Det er ingen `-model`-nedlasting og ingen `latest`-peker; `-chain` peker alltid på
   en lokal fil.
5. **Ingen nytteverdimåling av pattern-laget**, se 6.1 og 10.3. Dette er det viktigste
   evalueringshullet. `hostnames-counts.txt` har siffer og aktiverer laget (14
   familier), men korpuset er syntetisk og for lite til å måle nytte.
6. **Underscore-etiketter (`_tcp`) og IDNA/punycode er utenfor profilen.** De avvises i
   trening. En generert etikett som skulle begynne med `xn--` droppes og telles i
   `Invalid`-statistikken, fordi vilkårlig generert tekst ikke er gyldig IDNA.
7. **`{A1}`, `{AN2}`, `{H8}` er ikke innført.** Bokstavsekvenser representeres gjennom
   det lærte delordvokabularet, som planens kapittel 7.5 krever.
8. **Flere slots i samme familie bruker betinget fordeling på strukturell historikk**,
   ikke lært korrelasjon mellom konkrete slotverdier (planens kapittel 7.4).
9. **`debian/changelog` er ikke oppdatert**, siden ingen ny upstream-versjon er satt.
   Det hører til en release, jf. README «Things to keep in step». GoReleaser, nfpm og
   `debian/` trenger ingen endringer for de nye kommandoene — det er samme binær.
10. **Minnebruken ved store budsjetter er høy** (1.2 GB for 100 000 kandidater fra en
    142 000-ords modell). Det er eksakt top-K som koster; en omtrentlig beam-modus er
    bevisst *ikke* implementert, siden den ville være et annet rangeringsmål.

## 8. Bevisste avvik fra planen

Avvikene i `PLAN-MARKOV-REV.md` kapittel R6 er fulgt som de står: flate kommandoer,
`-zone` som flagg, `-chain` og `.mc`, og `-subzones` forankret i den faktiske ZoneDB-en.
I tillegg:

1. **Late overgangs-cursors, ikke eager iterasjon.** Planens kapittel 11.4 tillater
   eager iterasjon over vokabularet i første versjon og nevner late overganger som
   «senere». Eager var ikke brukbart: basisfordelingen gir vekt til nesten hele
   vokabularet, så hver node ville fått ~2000 barn. Fordelingen er i stedet representert
   eksakt men komprimert — en kort liste over tokens som en treffende kontekst har
   hevet, flettet med modellens ene delte basisrekkefølge — og gått gjennom med en
   cursor. Ingen token faller bort og ingen vekt tilnærmes; dette er en
   representasjonsendring, ikke pruning. Effekten på 10 000 kandidater fra
   `words.txt`-modellen var 14.3 s → 2.9 s og 4.0 GB → 0.57 GB, med identisk output.
2. **Ikke-kvalifiserte digitspenn blir ett literal-token per siffer**, ikke ett token
   for hele spennet. Planen sier bare «beholdes som faste literals». Per siffer holder
   vokabularet avgrenset, gjør enhver normalisert etikett kodbar, og gir `[0][1]` og
   `{N2}` som to stier til samme streng — nettopp duplikattilfellet planens kapittel
   16.3 ber om å teste.
3. **`-vocab-size` teller bare lærte merger.** Strukturtokens, enkelttegnene og
   `{Nw}`-tokens kommer i tillegg. Planens kapittel 6.3 ber om en eksplisitt regel som
   er synlig i inspeksjon; den heter `learned_merges_only_v1` og vises der.
4. **Modell-ID dekker ikke input-linjetellingene.** Antall leste og forkastede linjer
   lagres i modellen, men holdes utenfor hashen, slik at «identisk normalisert input og
   identisk konfigurasjon gir identisk payload» faktisk holder: to filer som normaliserer
   til samme etiketter får samme ID selv om de forkastet ulikt mange linjer.
5. **`Train` sorterer og dedupliserer selv.** Planen forutsetter at kalleren gjør det.
   Garantien om at rekkefølge ikke påvirker tellerne bør ikke hvile på hva kalleren
   husket å gjøre.
6. **Søket beskjærer stier som ikke kan fullføres innenfor `max_steps`.** En sti trenger
   minst «lukk etiketten» og «avslutt sekvensen» for å bli en kandidat. Uten dette ble
   `-max-expanded` brukt opp på grener som aldri kunne bli en kandidat ved stramme
   stegbudsjett. Beskjæringen er eksakt og mister ingen kandidat; orakelet gjør samme
   resonnement uavhengig.
7. **Ekstra flagg utover R1-tabellen**: `-min-context-support`, `-tau`, `-alpha`,
   `-epsilon`, `-max-line` og `-strict` på `markov-train`, og `-max-frontier`,
   `-max-expanded` og `-q` på `generate`. Planen krever at disse parameterne skal
   kunne måles (kapittel 8.4, 13, 17.2), og ablasjonene trenger dem. `-q` het
   `-quiet` i første leveranse og er omdøpt fordi flagget nå finnes på alle
   kommandoer; det slår av statuslinjen og sammendragene på stderr, aldri feil og
   aldri noe på stdout.
8. **Framdriftslinje når stderr er en terminal.** `generate` teller kandidater mot
   `-limit` og `markov-train` bytes mot filstørrelsen, så begge kan vise en måler;
   ventetiden på en forespørsel viser en spinner i stedet. Linjen tegnes om på
   samme linje og slettes når arbeidet er over, så sammendragene er uendret.
   Den finnes bare på en terminal: `-q`, et rør, en fil eller `TERM=dumb` gir
   samme stderr som før, og stdout er aldri berørt. Ingen kostnad i modellen
   eller i målingene; rammeverket ligger i `internal/cli/progress.go`.

## 9. Akseptansesjekken

Planens kapittel 22 og `PLAN-MARKOV-REV.md` kapittel R5, punkt for punkt.

- [x] CLI-et bygger med prosjektets verktøykjede (`make build`, `go 1.26` i go.mod).
- [x] Eksisterende søk og releasetester er ikke ødelagt; `query`/`combined` har egne
      grønne tester fra før, og usage-teksten beholder linjene sine.
- [x] `markov-train` tar en vanlig ordbok, ikke et DNS-databaseskjema.
- [x] Modellen inneholder enkelttegn, lærte delord og numeriske patterns når korpuset
      støtter det (fixturen gir 37 tegn, 22 merger, 2 `{Nw}`, 4 familier).
- [x] Ingen produksjonsord er hardkodet. Egen test: en modell trent på `alpha`,
      `alpine`, `almond`, `alder`, `algae` inneholder ikke `ftp`, `prod`, `www` eller
      `api`, men lærer `al`.
- [x] `{N2}` beholder bredde og ledende nuller; `www-01` og `www-1` er forskjellige
      skisser.
- [x] Pattern-score og sluttkostnad er med i kandidatens kostnad (egne tester).
- [x] Lazy generator matcher det uttømmende orakelet på små modeller.
- [x] Beste-sti-semantikk er dokumentert i README, man-siden og `rank_semantics`;
      marginal strengsannsynlighet loves ikke noe sted.
- [x] Output er unik, gyldig og i stigende score-rekkefølge frem til en eventuell
      eksplisitt ressursstopp.
- [x] Samme modell og input gir samme output.
- [x] `-limit` gjelder globalt på tvers av anchors.
- [x] En lokal fil med undersoner fungerer uten nettverk.
- [x] Ingen oppdiktet ZoneDB-implementasjon presenteres som ekte.
- [x] `-offline` er verifisert med en test som feiler ved ethvert nettverksforsøk.
- [x] `generate` resolver ingenting og rapporterer ingenting tilbake.
- [x] Stdout kan pipes direkte videre; status og feil går til stderr.
- [x] Ukjent modellversjon, feil data og overskredne ressursgrenser gir kontrollerte feil.
- [x] Første leveranse kan brukes uten noen implementert ActiveDNS-eksport.
- [x] De nye kommandoene er flate og wiret inn i `cli.go`-switchen.
- [x] `make check` og `make e2e` er grønne.
- [x] `man/activedns.1` og `README.md` dokumenterer de nye kommandoene.
- [x] Automatisk subzone-oppslag hentes fra sonebasen, ikke fra en hardkodet liste,
      og hver anchor bærer kilden sin (`target` / `zone-file` / `zonedb-children`).
- [x] Et kort svar fra sonebasen skiller mellom tomt resultat, lokal `-limit`,
      tokenets pagineringsgrense og nettverksfeil.

## 10. Vektet treningsinput — formatet `<antall> <ord>`

Lagt til etter leveransen av fase 0–5, på forespørsel: treningsfilen kan nå ha et
antall foran etiketten, og antallet skal påvirke sannsynlighetene for
tilstandsoverganger.

```text
148302 www
52140 mail
www-01
```

En linje uten antall veier 1, og formene kan blandes. Modellformatet er derfor
**versjon 2**; en versjon 1-fil avvises med en melding som sier hvilken versjon denne
builden leser.

### 10.1 Hvor vekten går inn — og hvor den bevisst ikke går inn

Dette er den eneste designbeslutningen i denne endringen som er verdt å diskutere.

| Størrelse | Vektet? | Hvorfor |
| --- | --- | --- |
| `Next.Weight` (overgangsteller) | **Ja** | Det er telleren i `P_ml(t\|h) = w(h,t)/C(h)`. Her *skal* et hyppig navn telle mer. |
| `Value.Weight` (verdifordeling i et numerisk slot) | **Ja** | Samme begrunnelse. |
| `Context.Support` (nevneren i `lambda(h) = D/(D+tau)`) | **Nei** | Teller *distinkte enheter*. En kontekst som bare finnes i én etikett er tynt belegg, og tallet 1 000 000 ved siden av den etiketten gjør ikke belegget tykkere. Vektet ville én hyppig etikett fått `lambda ≈ 1` og dermed modellens fulle tillit alene. |
| BPE-merger (`-min-pair-support`) | **Nei** | Terskelen betyr «så mange distinkte ord». Vektet kunne én etikett kjøpt seg et delord. |
| Numeriske familier (`-min-pattern-support`) | **Nei** | Samme: `supported_families_v1` krever belegg fra flere enheter, ikke fra flere observasjoner av den samme. |

Kort sagt: **antall flytter sannsynligheter, ikke struktur.** Testen
`TestWeightsDoNotMoveStructure` trener to modeller på samme ordsett, den ene med
`www` satt til 100 000, og krever at merger, familier og alle kontekst-supports er
identiske — og at modell-ID og korpusfingeravtrykk *ikke* er det.

Med alle vekter lik 1 er `Weight` tallmessig identisk med den gamle `Support`, så
uvektet trening gir samme sannsynligheter som før.

### 10.2 Hva som faktisk er verifisert

- `TestWeightsScaleTransitions`: korpus `{ab: 3, ac: 1}`, `tau=0`, `alpha=0` gir
  `P(b|a) = 0.75` og `P(c|a) = 0.25` eksakt; samme ord uten antall gir 0.5/0.5.
- `TestContextSupportCountsUnitsNotWeights`: `{ab: 1000, ac: 1}` gir kontekst-support
  2 for `a`, mens overgangen `a→b` veier 1000.
- `TestReadCounts`: 13 parsetilfeller, inkludert de to måtene å gjøre formatet feil på
  som ser like ut på overflaten — `www 148302` (felt i omvendt rekkefølge) rapporteres
  som `first field is not a count`, mens `5 www example` rapporteres som
  `more than a count and a label`.
- Gjentatte etiketter: antall summeres (`300 www` + `200 www` = 500), men en gjentatt
  linje *uten* antall veier fortsatt 1. Det var en feil i første utkast — jeg lot bare
  vektene summere, noe som i praksis gjorde en ordliste med duplikater til en vektet
  fil uten at noen hadde bedt om det. `TestReadCounts` fanget det.
- `TestCountsChangeTheRanking` (CLI): to modeller trent på samme ordsett, med og uten
  antall, gir forskjellig rekkefølge, og den vektede starter på `www`.
- Blandet fil og omvendt format rapporteres på stderr; `-strict` gjør dem til exit 1
  uten at noen modellfil skrives.

### 10.3 Demonstrasjon på `hostnames-counts.txt`

Filen ligger i repoet, 240 etiketter. **Antallene i den er oppdiktet** — formet slik en
reell frekvensfordeling ser ut (noen få tjenestenavn langt foran en lang hale), for at
vektingen skal kunne kjøres og ses virke. Det står i filhodet også. Den sier ingenting
om hva som faktisk er deployert noe sted.

Samme 240 ord, med og uten antall, `generate -words -limit 8`:

```text
med antall:   www mail smtp ns1 ns2 api ftp web
uten antall:  dev test api www ns web app s
```

Uten antall rangerer modellen etter hvor mange distinkte ord som deler en skrivemåte,
og får `dev`/`test` først og en naken `s` på åttende plass. Med antall rangerer den
etter hva inputen faktisk så.

Denne filen har siffer, og det lukker en del av hullet i kapittel 6.1: familieanalysen
finner nå 14 familier (`www{N2}`, `node{N2}`, `host{N3}`, `srv{N2}`, `ns{N1}`, …), så
pattern-laget er i det minste aktivt på et korpus. Det er fortsatt **ikke** en
nytteverdimåling: korpuset er syntetisk, 240 ord stort, og 38 utviklingsord er for få
til å si noe. Punkt 5 i kapittel 7 står derfor uendret.

Evalueringsharnessen leser nå antall (`eval.SplitEntries`), fordi en harness som
stilltiende forkastet dem ville målt en annen modell enn den kommandoen trener.

### 10.4 Hva et antall ikke er

`markov-inspect` skriver `weight policy: line_counts_v1 (input counts scale the
transition probabilities only)`, og README og man-siden sier det samme: et antall sier
hvor vanlig navnet var **i inputfilen**. Det er ikke et mål på at navnet finnes, og det
er ikke en sannsynlighet for at det resolver.

## 11. Sonestøtte — `zones <domene>` og automatisk `-subzones`

Lagt til etter leveransen av fase 0–5, på forespørsel. `activedns-go v0.3.0` har
sonemetoder, og det var nettopp det fase 6 manglet (kapittel 7, punkt 2 i den gamle
listen). Oppgraderingen er rent additiv: `client.go`-dokumentasjonen og `version.go`
er det eneste som er endret i v0.2.0-filene, og `Query`, `QueryCombined`, `Next`,
`Page` og `Record` er uendret.

### 11.1 Arbeidsdelingen mellom `zones` og `query`

```
activedns zones gov.it            de 20 sonene gov.it delegerer
activedns query '*.agid.gov.it'   navne- og adresseoppføringene under én av dem
```

Dette er planens begrepsskille (kapittel 2) gjort til to kommandoer: en delegert sone
og et navn sett under domenet er ikke det samme. `zones` leser
`/api/v2/zones?by=children`, som er NS-delegeringene; `query` er passiv DNS.

Ett funn fra kjøringen mot det levende API-et, som er verdt å kjenne: **`query
'*.gov.it'` virker ikke.** API-et svarer `400: wildcard must be under a registrable
domain`, og det samme gjelder `*.it` og `*.co.uk`. `gov.it` er et offentlig suffiks.
For et offentlig suffiks er `zones` derfor det spørsmålet som har et svar, og
oppskriften er `zones gov.it` først og `query '*.<barnesone>'` etterpå. Dette er en
regel på API-siden; CLI-et har ingen kode som påvirker den.

Et beslektet funn i samme kjøring: et wildcardsøk svarer med oppføringene til navnene
under domenet, og en slik oppføring kan peke på et navn **utenfor** domenet —
`query '*.agid.gov.it'` ga blant annet `…eu-south-1.elb.amazonaws.com`. Det er
API-ets oppførsel, ikke en filtrering CLI-et gjør eller lar være å gjøre.

### 11.2 `anchors.ChildrenProvider`

Provideren implementerer den samme `anchors.Provider` som filprovideren, slik R4.3
krever, og R4.2-kravene er oppfylt slik:

| Krav (R4.2 / planens 20.1) | Hvordan |
| --- | --- |
| paginering | `Zones` + `NextZones` til `Max` soner, listen slutter, eller tokenet nekter |
| gjentatt cursor | `NextCursor <= forrige` gir feil, ikke en evig løkke |
| domenegrense | `hostname.IsDescendant` på etikettgrense, ikke `strings.HasSuffix` |
| dedup | normalisert navn i et `seen`-sett, på tvers av sider |
| maks antall anchors | `Max`, standard 100 = én forespørsel; `Stats.Truncated` sier at taket stoppet |
| eksplisitt trunkeringsstatus | `ChildrenStats`: `Known`, `KnownCapped`, `Pages`, `Truncated`, `TokenLimited`, `OffRoot` |
| tomt ≠ nettverksfeil ≠ ufullstendig | tomt svar er 0 soner, 403 på en **senere** side gir sonene så langt + `TokenLimited`, 403 på **første** side og alle andre feil er en feil |
| `-offline` slår ut før kallet | `-offline` uten `-zones-file` er en usage-feil (exit 2); testen feiler ved ethvert nettverksforsøk |
| ingen ny obligatorisk token | den innebygde public-tokenet holder; `gov.it` og `it` ble hentet uten `ACTIVEDNS_TOKEN` |

`Children` beholder API-ets rekkefølge (sist sett først), som er det `zones` skriver.
`Descendants` sorterer på navn, slik filprovideren gjør, fordi generatoren skal
produsere i samme rekkefølge to ganger på samme soneliste. Datagrunnlaget kan
naturligvis endre seg mellom kjøringer — det er en nettverkskilde, og determinismen
gjelder gitt samme svar.

### 11.3 Hva som er verifisert

`src/internal/anchors/children_test.go` kjører provideren mot en falsk `ZoneLister`,
uten server: paginering over to sider med riktig cursor, sortert `Descendants`,
taket (`Max` og standardverdien), etikettgrensen (`badexample.com`,
`example.com.evil.net` og roten selv forkastes og telles), dedup på tvers av sider,
fastlåst cursor, 403 på senere side mot nettverksfeil, 403 på første side, manglende
klient og avbrutt kontekst.

`src/internal/cli/zones_test.go` kjører hele kommandoen mot en `httptest`-server:
standardutdata, `-json` med datoene, paginering med rapportert `-limit`-stopp,
tokengrense, tomt svar, API-feil (som ikke skal rapporteres som «ingen soner»),
lokal fil, usage-feil og en soneliste utenfor domenet. `generate -subzones` har to nye
tester: at den bygger på sonene API-et svarer med og merker kildene, og at et mislykket
oppslag stopper kjøringen istedenfor å generere fra målet alene som om sonene var
sjekket.

Mot det levende API-et (`go test -tags e2e -run E2EZones`) er to tester grønne: hver
linje fra `zones gov.it` ligger under `gov.it` og domenet selv er ikke med, `-json`
gir fullstendige oppføringer, og `zones -limit 150 it` henter to sider uten
duplikater. Hele `make check` er grønn.

### 11.4 Hva som ikke er koblet opp

`v0.3.0` har også `Client.Zone` (sonen et navn ligger i: NS-sett, SOA, DS, DNSKEY,
med antall soner som deler hver verdi) og `Client.Nameservers` (navnetjenerne på en
adresse). Ingen av dem har en kommando i CLI-et. Det var ikke det som ble bedt om, og
de står ubrukt heller enn halvveis eksponert.
