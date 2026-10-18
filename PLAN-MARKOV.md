# PLAN.md - ActiveDNS: hybrid Markov-modell og hostname-generator

Dato: 2026-10-18  
Status: Implementeringsplan. Funksjonene nedenfor er ikke en beskrivelse av allerede implementert kode.  
Primærspråk: Go, i det eksisterende `activedns-cli`-prosjektet.

## 0. Oppdrag til AI-en som skal implementere dette

Utvid eksisterende `activedns-cli` med en lokal, deterministisk generator for vertsnavnkandidater. Generatoren skal bruke en Markov-modell med en blanding av enkelttegn, lærte ord/delord og parametriserte tokens, for eksempel `{N2}`. Begynn med en vanlig tekstordbok som treningsgrunnlag. Eksport fra ActiveDNS-databasen finnes ikke ennå og skal ikke være en forutsetning for en fungerende første leveranse.

Les eksisterende kode, `go.mod`, kommandostruktur, tester og eventuelle repository-instruksjoner før du gjør endringer. Behold eksisterende søkefunksjoner, CLI-konvensjoner, byggoppsett og utgivelsesløp. Ikke opprett et nytt prosjekt eller bytt CLI-rammeverk uten en konkret teknisk grunn. Eksempelnavn på pakker i denne planen er forslag; tilpass dem til repository-et.

Implementer vertikale, testbare leveranser i rekkefølgen i kapittel 21. Den første fungerende versjonen skal kunne trene en modell på en lokal ordbok, inspisere modellen og strømme rangerte kandidater til stdout eller fil. Den skal også kunne bruke en lokal fil med kjente undersoner. Ikke stopp ved bare å lage grensesnitt, kommandostubber eller en tokenizer.

En helhetlig implementering av fasene 0-5 er første leveranse. Produksjonskobling mot ZoneDB, reell DNS-eksport, hierarkisk DNS-trening og modellpublisering er etterfølgende faser. Beskriv eksplisitt hvilke av disse som er implementert; en mock skal aldri presenteres som en fungerende produksjonsintegrasjon.

### Bindende beslutninger

- Bruk Go i eksisterende CLI. Ingen Python-, GPU-, LLM- eller ekstern ML-tjeneste skal kreves for vanlig trening og generering i første versjon.
- Start med ordbok som datakilde. Gjør datakilden utskiftbar uten å endre generatorens kjerne.
- Bruk **én hybrid tokenmodell**, ikke tre uavhengige generatorer for ord, tegn og tall som blandes med vilkårlige scorer.
- Lær ord/delord datadrevet. `ftp`, `prod`, `api` og `www` er eksempler, ikke et hardkodet produksjonsvokabular.
- Et mønstertoken som `{N2}` er atomisk i Markov-konteksten. Det skal ikke tokeniseres som tegnene `{`, `N`, `2`, `}`.
- Generer i rangert rekkefølge med best-first/uniform-cost search og late mønsterekspansjoner. Ikke bruk DFS, vanlig BFS eller tilfeldig sampling som produksjonsstandard.
- Bevar ledende nuller: `{N2}` kan representere `00` til `99`.
- Utfør ingen DNS-validering, portskanning eller innsending av funn fra `generate`.
- Stdout skal bare inneholde resultatdata. Status, advarsler og fremdrift går til stderr.
- Ingen skjult telemetri, målinnsamling eller nye krav om API-token.
- Nettverkstilgang skal kunne slås helt av. Lokal trening og lokal generering skal kunne testes uten nettverk.

### Hva planen ikke lover

Ordmodellen skal ikke omtales som et bevis på at kandidatene finnes i DNS. En høy modellscore er ikke en kalibrert sannsynlighet for at en vert eksisterer. En vanlig ordbok kan utvikle og teste algoritmen, men kan ikke fortelle hvor vanlig en etikett er på tvers av organisasjoner, hvilke soner som finnes, eller hvordan navn fordeler seg i DNS-hierarkiet.

## 1. Produktmål og forventet arbeidsflyt

ActiveDNS skal kunne tilby en nedlastbar modell som brukes lokalt til å foreslå vertsnavn. I den senere DNS-baserte versjonen bygges modellen fra ActiveDNS-observasjoner. Klienten kan hente kjente etterkommersoner fra ZoneDB og bruke hver av dem som et startpunkt.

Brukeren skal kunne gjøre dette:

```bash
activedns model train -input words.txt -output local.adns.json.gz

activedns generate example.com -model local.adns.json.gz -offline -limit 10000

activedns generate example.com -model local.adns.json.gz \
  -subzones -zones-file zones.txt -offline -limit 10000

activedns generate example.com -model local.adns.json.gz \
  -offline -limit 10000 -output candidates.txt
```

Senere, når faktisk ZoneDB-API og modellpublisering finnes:

```bash
activedns model update
activedns zones example.com
activedns generate example.com -subzones -limit 100000 | dnsx -silent -rl 100
```

ProjectDiscovery dokumenterer at `dnsx` tar vertsnavn fra en pipe, og at listeinput som standard kan leses fra stdin. Bruk denne formen i dokumentasjonen; ActiveDNS skal ikke avhenge av bestemte interne detaljer i `dnsx`. [R9]

`-limit` er et maksimum for **unike utskrevne kandidater totalt**, ikke per sone og ikke et antall DNS-forespørsler. `generate` sender ingen DNS-forespørsler.

### Avgrensning av `-subzones`

`generate example.com` bruker måldomenet som eneste startpunkt. `-subzones` aktiverer innhenting av kjente etterkommersoner, fra lokal fil eller senere fra ZoneDB. Begge former inkluderer måldomenet selv som et startpunkt.

Dette gjør nettverksoppførselen eksplisitt og viderefører den planlagte kommandoen `activedns generate example.com -subzones`. Ikke innfør automatisk måloppslag uten denne bryteren som en sideeffekt av modellgenerering.

## 2. Begreper som må holdes adskilt

| Begrep | Betydning i implementeringen |
| --- | --- |
| DNS-etikett / DNS-label | En del mellom punktum, eksempelvis `ftp-prod-01`. |
| Modelltoken | En enhet i Markov-modellen: `ftp`, `-`, `p`, `{N2}` eller et struktur-token. |
| Mønster / pattern | En parametrisert del av en etikett, eksempelvis et tall med fast bredde. |
| Prefiks | Ett eller flere nye navnenivåer foran et startpunkt, eksempelvis `api` eller `api.dev`. |
| Startpunkt / anchor | Måldomenet eller en kjent etterkommersone, eksempelvis `dev.example.com`. |
| Markov-kontekst | Et begrenset antall tidligere **tokens**, ikke tegn eller DNS-nivåer. |
| Genereringsdybde | Antall **nye DNS-etiketter** som legges foran startpunktet. |
| Registrerbart hoveddomene | Dedupliseringsenhet i senere DNS-trening, etter valgt PSL-policy. Ikke nødvendigvis en sonegrense. |
| Støtte / support | Antall distinkte kildeenheter som støtter en feature. Enheten avhenger av datakilden. |
| Score | Negativ logaritme av den definerte modellvekten for en genereringssti. Lavere er bedre. |

Ikke bruk ordet `label` om både DNS-etiketter og vilkårlige delord i typer og offentlig dokumentasjon. Bruk eksempelvis `DNSLabel`, `Token` og `Anchor`.

En DNS-etikett og en delegert DNS-sone er forskjellige begreper. ZoneDB-resultater er kjente soner, ikke en komplett liste over alle interessante navnegrener. Det skal være mulig å legge til andre anchor-kilder senere uten å merke dem feilaktig som delegeringer.

## 3. Arkitektur og grenser

Bygg en lokal modellpakke som inneholder tokenizer, Markov-statistikk, mønsterstatistikk og metadata. Generatoren skal ikke kjenne PostgreSQL, ZoneDB-endepunkter eller innsamlingspipeline.

```text
Ordbok / senere observasjonseksport
        |
        v
Normalisering og kildeenheter
        |
        v
Mønsteranalyse + BPE-tokenizer
        |
        v
Støtteberegning + token-n-grammodell + tallfordelinger
        |
        v
Versjonert lokal modellfil
        |
        v
Best-first-generator <--- lokale anchors / senere ZoneDB-adapter
        |
        v
Validerte kandidatstrenger -> stdout eller fil
```

Dette er en logisk skisse, ikke krav om separate prosesser. Første versjon skal være enkel å bygge og kjøre som én CLI.

### Foreslåtte ansvarsområder

```text
cmd/activedns/                 Integrasjon i eksisterende kommandotre
internal/generate/            Generator, heap, cursors, grenser, output
internal/model/               Modelltyper, trening, score, serialisering
internal/tokenizer/           Beskyttede tokens, BPE, kanonisk tokenisering
internal/pattern/             Numeriske mønstre og verdifordelinger
internal/corpus/              Ordbok og senere scoped-observasjoner
internal/anchors/             Filprovider og senere ZoneDB-provider
internal/hostname/            Normalisering, syntaks og lengdekontroll
internal/modelcache/          Senere nedlasting og cache
```

Slå sammen pakker dersom dette passer bedre i eksisterende kode. Unngå sirkulære avhengigheter og et stort generisk plugin-system.

## 4. Datakilder: ordbok først

### 4.1 Ordbokformat i første leveranse

`-input words.txt` skal akseptere en UTF-8-tekstfil med én kandidatetikett per linje. Innholdet kan være en naturlig språkordbok eller en eksisterende liste med DNS-prefikser. Ingen bestemt ordbok skal lastes ned automatisk.

Eksempel:

```text
ftp
prod
production
www
www-01
www-02
ftp-prod
api-test
web-prod-01
web-prod-02
backup
```

Regler:

1. Fjern linjeavslutning og omkringliggende ASCII-whitespace. Håndter CRLF og en eventuell UTF-8-BOM på første linje.
2. Hopp over tomme linjer og hele kommentarlinjer som begynner med `#` etter trimming. Ikke støtt inline-kommentarer.
3. Normaliser ASCII-bokstaver til små bokstaver.
4. Standardformatet inneholder én etikett, ikke FQDN-er eller flernivåprefikser. Linjer med punktum skal avvises/telles som feil, ikke tolkes med heuristikk.
5. Behold den opprinnelige normaliserte strengen frem til mønster- og frekvensanalysen er ferdig.
6. Identiske normaliserte linjer skal telles én gang som standard. Gjentakelser i filen er ikke DNS-observasjoner eller forskjellige organisasjoner.
7. Tell og rapporter hvorfor linjer ble forkastet. Ingen stille korrigering som gjør et ugyldig ord til et annet gyldig vertsnavn.
8. Tomt gyldig datasett skal gi en feil og ingen modellfil.

Tilby `-strict` for å stoppe ved første ugyldige datalinje. Uten `-strict` kan ugyldige linjer hoppes over, men det skal skrives en oppsummering til stderr og til treningsmetadata.

En eventuell stor ordbok med Unicode skal ikke automatisk translittereres. Første versjon bruker ASCII-vertsnavnprofilen i kapittel 5. Dette er et bevisst utviklingsscope, ikke en påstand om at DNS bare støtter ASCII.

### 4.2 Kildeenheten i ordbokmodus

Bruk en stabil identitet for hvert unikt normalisert oppslagsord:

```text
support_kind = unique_entry
unit_id      = identiteten til den normaliserte ordlistenoppføringen
```

Et ord er **ikke** et kunstig registrerbart domene. Metadata, statistikk og UI skal ikke kalle denne støtten `domain_count`.

Per oppføring skal en identisk feature bare bidra én gang til støtteberegningen. En feature kan være et BPE-par, en Markov-overgang eller en konkret mønsterverdi. At samme par eller overgang gjentas inne i samme ord skal ikke uten videre bli flere stemmer.

Ordbokmodus er tilstrekkelig til å teste struktur, serialisering, rangering og generalisering. Den kan ikke gi de samme frekvensene som senere DNS-trening.

### 4.3 Grensesnitt for senere scoped-data

Definer et lite internt inputformat som ikke forutsetter en databaseklient:

```go
type Sample struct {
    UnitID string
    Text   string
    Kind   SampleKind
}
```

`SampleKind` skiller minst mellom en enkelt etikett og et relativt flernivåprefiks. Det er kildeadapteren som bestemmer `UnitID` og beskriver dens semantikk i metadata.

Senere kan en normalisert eksport se slik ut:

```json
{"scope":"example.com","relative_name":"ftp.customer-12341"}
{"scope":"example.com","relative_name":"ftp.customer-56789"}
{"scope":"example.net","relative_name":"ftp"}
```

I denne modusen er `scope` allerede bestemt av eksportlaget. Treningskjernen skal ikke gjette registrerbart hoveddomene fra tilfeldige strenger. En egen eksportadapter kan gjøre PSL-oppslaget.

For ovenstående observasjoner skal etiketten `ftp` ha støtte fra to hoveddomener, ikke tre.

### 4.4 Separate typer trening

Modellmetadata skal skille mellom:

```text
label_dictionary      Bare enkeltetiketter; ingen lært DNS-hierarkistruktur
relative_prefixes     Relativt flernivåkorpus; støttetype må oppgis
scoped_dns            Observasjoner med reell registrerbar domeneenhet
```

Ikke lat som en modell har lært flere DNS-nivåer fordi inputordboken inneholder `prod`, `eu` og `api` på hver sin linje.

## 5. Normalisering og vertsnavnprofil

DNS-protokollen tillater flere typer etikettinnhold enn det som er hensiktsmessig i vanlige vertsnavn. `{` og `}` er derfor ikke globalt forbudt i DNS, selv om de er utenfor profilen vi velger for denne generatoren. RFC 2181 skiller nettopp mellom DNS-navn og applikasjoners restriksjoner. [R6]

Første versjon skal produsere ASCII-kandidater med:

- `a-z`, `0-9` og `-` i genererte etiketter.
- Verken ledende eller avsluttende bindestrek.
- Minst ett tegn i hver generert etikett.
- Maksimalt 63 oktetter per etikett.
- Gyldig total DNS-wirelengde, beregnet som `1 + sum(1 + len(label)) <= 255`.

Lengdegrensene kommer fra RFC 1035. At en vertsnavnetikett kan begynne med et siffer er beskrevet i RFC 1123. [R7] [R8]

Root-argumentet normaliseres til lowercase og uten avsluttende punktum. Avvis tomme etiketter, whitespace, slash, URL-skjema og strenger som er IP-adresser. En kandidat må ikke komme utenfor det eksplisitte måldomenet.

Vær særlig presis på skillet mellom presentasjonslengde og wirelengde. Ikke implementer grensen som bare `len(name) <= 255` på tekstformen.

### Intern pattern-syntaks

`{N2}` er en menneskelesbar representasjon i inspeksjon og dokumentasjon. Det interne formatet skal være en typet verdi, eksempelvis `NumericPattern{Width: 2}`. Rå klammeparenteser fra input skal ikke kunne bli tolket som kjørbare mønstre ved et uhell.

Første ordbokparser avviser rå `{` og `}`. Dersom generiske DNS-labels støttes senere, må bokstavelige tegn ha eksplisitt escaping eller en separat typed representasjon.

Underscore-etiketter som `_tcp` og `_acme-challenge` er utenfor første vertsnavnprofil. Punycode-/IDNA-etiketter som `xn--...` skal ikke muteres med generell token- og pattern-generering. Avvis dem i første treningsprofil eller behold dem kun gjennom et senere eksplisitt literal-opplegg. Ikke påstå at vilkårlig generert `xn--`-tekst er gyldig IDNA.

## 6. Hybridtokenisering: tegn, delord og patterns i samme kjede

### 6.1 Representasjon

En modelltoken skal ha en entydig ID og type. Et forslag:

```go
type TokenID uint32

type TokenKind uint8

const (
    TokenLiteral TokenKind = iota
    TokenNumeric
    TokenBOS
    TokenEOS
    TokenLabelStart
    TokenLabelEnd
)

type Token struct {
    ID      TokenID
    Kind    TokenKind
    Literal string
    Width   uint8
}
```

Et enkelttegn og et ord kan begge være `TokenLiteral`: lengden kan være én eller flere bytes. `{N2}` er `TokenNumeric` med bredde 2 og ingen literaltekst.

Det skal finnes en samlet overgangsmodell over disse token-ID-ene. Det skal ikke være nødvendig å velge mellom en ordgenerator og en tegngenerator for å produsere `ftp-prod-04`.

Illustrative tokeniseringer:

```text
ftp-prod      -> [ftp] [-] [prod]
www-04        -> [www] [-] [N2]
web-prod-01   -> [web] [-] [prod] [-] [N2]
backupx       -> [backup] [x]
ukjentord     -> en deterministisk blanding av delord og enkelttegn
```

Eksemplene viser ønsket representasjon. Ikke legg inn forventning om at en automatisk tokenizer alltid finner akkurat disse menneskelige ordgrensene.

### 6.2 Velg deterministisk BPE i første versjon

Bruk en BPE-inspirert tokenizer som starter med enkelttegn og lærer vanlige tilstøtende tokenpar. BPE og subword-tokenisering er etablerte mekanismer for å representere hyppige deler som større enheter samtidig som sjeldne ord kan deles opp. Referanseimplementasjonen viser også hvordan fletteoperasjoner kan læres og gjenbrukes. [R1] [R2]

BPE velges her for determinisme og en liten, testbar Go-implementering. Det er ikke en beslutning om at BPE nødvendigvis gir best DNS-dekning. Unigram-tokenisering kan evalueres senere bak samme grensesnitt.

**Beskytt følgende grenser mot BPE-fletting:**

- Pattern-tokens.
- Bindestrek.
- DNS-etikettgrenser og sekvensgrenser.
- Digitspenn som er besluttet bevart som literals.

BPE-fletting skal i første versjon bare skje inne i sammenhengende alfabetiske spenn. Dermed kan `ftp-prod` bli `ftp`, `-`, `prod` uten at hele strengen må bli én udelelig token.

### 6.3 Trening av BPE

Foreslått første algoritme:

1. Normaliser og dedupliser input.
2. Identifiser numeriske familier som beskrevet i kapittel 7.
3. Del hver oppføring i beskyttede enheter og alfabetiske spenn.
4. Start alfabetiske spenn som enkelttegn.
5. Tell støtte for tilstøtende par, med maksimalt én stemme per kildeenhet og par i den aktuelle iterasjonen.
6. Velg paret med høyest støtte. Ved lik støtte: en stabil, dokumentert leksikografisk tie-break.
7. Flett alle ikke-overlappende forekomster av paret deterministisk fra venstre mot høyre.
8. Fortsett til vokabularbudsjettet er nådd eller ingen par oppfyller minimumsstøtten.
9. Lagre fletteoperasjonene i rangert rekkefølge i modellen.

En enkel full opptelling per iterasjon er akseptabel som en liten korrekthetsreferanse, men skal merkes som referanseimplementasjon. Den skalerbare treneren skal gjenbruke parindekser eller trene tokenizer på et avgrenset, deterministisk utvalg. Se kapittel 18.

Vokabularbudsjettet inkluderer eller ekskluderer faste spesialtokens etter en eksplisitt regel. Gjør denne regelen synlig i `model inspect`. Et forslag er at `-vocab-size` gjelder lærte literal-tokens, mens faste struktur- og pattern-tokens kommer i tillegg.

### 6.4 Kanonisk tokenisering

Det skal finnes én offentlig tokeniseringsfunksjon som alltid bruker samme normalisering, family-policy og rangerte BPE-flettinger som under trening:

```go
EncodeLabel(label string) (EncodedLabel, error)
```

Resultatet inneholder både strukturelle tokens og de konkrete verdiene i numeriske slots.

Ingen tilfeldig BPE-dropout i produksjonstrening, scoring eller generering. Ikke gjør en tokenizer til en generell grammatikk-parser med mange alternative segmenteringer i første versjon.

**Viktig:** Deterministisk tokenisering av input betyr ikke automatisk at Markov-generatoren bare kan produsere én tokensti per ferdig streng. `ftp` kan for eksempel dannes som `[ftp]` eller `[f][t][p]`. Derfor må generatoren ha eksplisitt score-semantikk og duplikathåndtering, jf. kapittel 10.

## 7. Numeriske patterns og hva Alpha/Alphanumeric betyr

### 7.1 Numeriske tokens

`{Nw}` betyr et ikke-negativt desimaltall med **nøyaktig w tegn**, inkludert eventuell nullpadding:

```text
{N1}: 0 ... 9
{N2}: 00 ... 99
{N3}: 000 ... 999
```

`01` og `1` er forskjellige verdirepresentasjoner og tilhører forskjellige bredder. Lagre verdien som en streng eller som `(integer, width)`, aldri som et utypet heltall som mister bredden.

Ikke sett likhetstegn mellom `www-{N2}` og et uniformt valg mellom 100 kandidater. Mønsteret definerer rommet; statistikken bestemmer rekkefølgen.

### 7.2 Ikke generaliser hvert siffer blindt

En konservativ første policy skal være `supported-families`:

- Finn maksimale sammenhengende digitspenn.
- Lag en kandidatskisse med faste literaler og digitbredder.
- En skisse blir en genererbar pattern-familie når den har tilstrekkelig kildeenhetsstøtte og minst to forskjellige observerte verdier i slotten som generaliseres.
- Vurder hver slot separat dersom skissen har flere digitspenn.
- Digitspenn som ikke kvalifiserer, beholdes som faste literals.
- Standard maksimal generalisert tallbredde i ordbokfasen: 3. Dette er et konfigurerbart startvalg, ikke en DNS-egenskap.

Dette hindrer at et isolert ord som `ipv6` umiddelbart blir en påstand om at alle `ipv0` til `ipv9` er like interessante. Dersom faktisk datasett støtter variasjon, kan en familie læres. Ikke hardkod spesialregler for `ipv6`, `sha256` eller bestemte leverandørnavn som erstatning for denne policyen.

Oppbevar family-policyen i modellfilen slik at en ny kandidat tokeniseres konsekvent med trening. En kandidatverdi som ikke var observert, kan likevel mappes til en allerede godkjent familie.

Senere kan mer aggressiv normalisering være en eksplisitt treningsopsjon. Den må evalueres separat.

### 7.3 Mønsterstøtte og verdistøtte er forskjellige tellere

Eksempel fra senere DNS-data:

```text
www-00.example.com
www-01.example.com
www-02.example.com
www-01.example.net
```

For familienstøtte bidrar `example.com` bare én gang. For den konkrete verdien `01` er støtten to domener. Verdiene `00` og `02` har støtte ett domene hver.

Frekvenser for forskjellige verdier kan ikke ukritisk deles på antall domener som støtter familien: ett domene kan inneholde flere verdier. Normaliser den konkrete verdifordelingen med summen av de valgte verdivektene. Den samme regelen gjelder Markov-overganger.

### 7.4 Verdifordeling i første versjon

Estimer `Q(value | history, Nw)` fra verdienes støtte. Bruk samme begrensede, strukturelle tokenhistorie som er tilgjengelig **før** pattern-tokenet velges. Ikke la denne fordelingen avhenge av en fremtidig literal som generatoren ennå ikke har valgt.

Fordelingen kan falle tilbake til kortere historikk og til slutt til en global fordeling for bredden. Foretrekk kontekst som skiller `www-` fra `dns-` når den finnes.

For en enkel, veldefinert utforsking av ikke-observerte verdier:

```text
K = 10^width
Q(v) = (1 - epsilon) * count(v) / sum(counts) + epsilon / K
```

Forslag til utviklingsstandard: `epsilon = 0.05`. Det er et valg som skal lagres og evalueres, ikke et optimalt estimat. `epsilon = 0` betyr bare observerte verdier. Dersom ingen kontekst har observerte verdier, skal modellen enten ha en eksplisitt uniform fallback eller avvise pattern-tokenet; dette må fremgå av modellens policy. Standard: bruk breddefordelingen, og avvis hvis også denne mangler.

Observerte verdier sorteres etter `Q`, med stigende verdi ved lik score. Ikke-observerte verdier kan leveres av en teller som hopper over observerte verdier. Ingen trenger å allokere `10^width` strenger for å levere de første kandidatene.

Mønstre med flere slots bruker i første versjon betingede fordelinger basert på strukturell historikk, ikke en påstått lært korrelasjon mellom alle konkrete slotverdier. Dokumenter denne begrensningen. En senere modell kan inkludere tidligere valgte slotverdier eller lære leddfordelinger.

### 7.5 Alpha og Alphanumeric

Første versjon skal **ikke** normalisere alle bokstavsekvenser til `{A8}` eller alle blandede identifikatorer til `{AN12}`. Vanlige bokstavsekvenser skal representeres gjennom det lærte subword-vokabularet med enkelttegn som basis.

Dette er nettopp hybridmodellen: `ftp`, `prod`, `backup`, `a` og `x` kan eksistere sammen som literal-tokens. Den trenger ikke en ubegrenset alphabetisk wildcard-generator for å produsere nye bokstavkombinasjoner.

Hvis `{A1}`, `{AN2}` eller `{H8}` innføres senere, må de ha:

1. Et eksplisitt endelig alfabet og bredde.
2. En navngitt, normalisert verdifordeling eller en rangert undergenerator med korrekt scoregrense.
3. Grenser for ekspansjon og et dokumentert forhold til resten av modellscoren.
4. Konkret dokumentasjon på nytte ved likt kandidatbudsjett.

Ikke legg inn støtte som ser implementert ut, men bare ekspanderer alle bokstavkombinasjoner.

### 7.6 Tilfeldige ID-er og terskler

Minimumsstøtte filtrerer mange tilfeldige **bokstavelige** navn. Den løser ikke problemet hvis alle slike navn først kollapser til samme abstrakte `{AN32}`-mønster: da kan selve mønsteret bli svært vanlig.

Derfor skal lange tilfeldige ID-er ikke gjøres til generelle pattern-regler automatisk. En kjent `customer-12341.example.com` kan fortsatt brukes som et **konkret anchor** uten at `12341` trenger å inngå i den globale generatoren.

## 8. Trening av Markov-modellen

### 8.1 Sekvenser og struktur

Bruk eksplisitte sekvens- og etikettgrenser. En ordbokoppføring kan representeres slik:

```text
BOS -> LABEL_START -> [ftp] -> [-] -> [prod] -> LABEL_END -> EOS
```

`BOS` er kun startkontekst og skal aldri predikeres som vanlig output. De andre struktur-tokenene skal ha eksplisitte regler for hvor de kan brukes. De skal aldri skrives til kandidatoutput.

Tell n-grammer over tokens. Med `-context 3` kan modellen bruke inntil tre foregående tokens ved valg av neste token. Dette tilsvarer maksimalt fire tokens i et lagret n-gram. Bruk `context`, ikke en tvetydig `depth`-parameter, om denne innstillingen.

I første versjon skal følgende være forskjellige konfigurasjoner:

```text
max_context_tokens = 3    Markov-minne
max_depth         = 1    Nye DNS-etiketter foran et anchor
numeric_max_width = 3    Maksimal generalisert tallbredde
```

N-grammodeller, kontekstbegrensning og interpolerte modeller er etablerte metoder; NLTK-dokumentasjonen er en nyttig API- og begrepsreferanse, men skal ikke være en runtime-avhengighet. [R3]

### 8.2 Tellere

For hver kildeenhet samles distinkte features før opptelling:

```text
transition_support(history, next_token)
context_support(history)
pattern_support(symbolic_family)
pattern_value_support(history, pattern_token, value)
literal_label_support(original_label)
```

En feature må kunne serialiseres til en stabil nøkkel. I scoped DNS-modus er `UnitID` det registrerbare hoveddomenet. Flere RR-typer, IP-adresser, identiske etiketter på forskjellige dybder og gjentatte observasjoner skal ikke gi ekstra støtte for samme feature under samme hoveddomene.

Det er viktig å være presis om garantien: deduplisering gir maksimalt én stemme **per feature og domene**. Et stort domene kan fortsatt introdusere mange forskjellige features. Dette er ikke det samme som at hvert domene har nøyaktig lik total innflytelse på alle modeller.

Bruk `uint64` for støtte. Avvis overflow ved innlesing og summering. Identiske normaliserte data i forskjellig rekkefølge skal gi identiske tellere.

### 8.3 Minimumsstøtte

Hold disse tersklene adskilt:

- Minimumsstøtte for at et BPE-par skal flettes.
- Minimumsstøtte for at en numerisk familie skal generaliseres.
- Minimumsstøtte for kontekster/overganger i modellen.
- Minimumsstøtte for at et bokstavelig navn skal være med i en senere observert toppliste.

Ikke filtrer bort alle sjeldne konkrete tallvarianter før pattern-familier er telt. Hundre forskjellige, sjeldne etiketter kan samlet gi en godt støttet struktur. Hold samtidig igjen vilkårlig generalisering av tilfeldige ID-er, jf. 7.6.

I ordbokmodus er standardstøtten for overganger 1, slik at en deduplisert ordbok faktisk kan brukes. I DNS-modus skal domeneterskelen være eksplisitt konfigurerbar. Verdien X er ikke bestemt i denne planen.

### 8.4 Normaliserte overgangsvekter

For en historikk `h`, la:

```text
c(h,t) = støtte for overgangen fra h til token t
C(h)   = sum_t c(h,t)
D(h)   = støtte for selve konteksten h
```

Definer den lokale fordelingen:

```text
P_ml(t | h) = c(h,t) / C(h)
```

Ikke bruk `c(h,t) / D(h)` som en kategorisk fordeling. Flere forskjellige neste tokens kan forekomme under samme kildeenhet, slik at den summen kan bli større enn 1.

Bruk en enkel interpolert variable-context-modell:

```text
lambda(h) = D(h) / (D(h) + tau)
P(t | h)  = lambda(h) * P_ml(t | h)
            + (1 - lambda(h)) * P(t | suffix(h))
```

Hvis konteksten mangler eller er under valgt minimumsstøtte, settes `lambda(h) = 0`. `suffix(h)` fjerner det eldste tokenet.

For tom historikk brukes en normalisert grunnfordeling over modellens output-vokabular. Et lite, eksplisitt additivt gulv kan brukes for basis-tegn slik at disse ikke forsvinner helt etter BPE-fletting. Definer og lagre gulvet i modellen. Ikke tilfør tilfeldige nye pattern-typer gjennom denne smoothingen.

Foreslått referanse for grunnfordelingen:

```text
P0(t) = (c(empty,t) + alpha * prior(t))
        / (sum_t c(empty,t) + alpha * sum_t prior(t))
```

`prior(t)` er 1 for faste alfabetiske enkelttegn og 0 ellers i første versjon. `alpha` kan starte på 0.01. `tau` kan starte på 10. Begge er utviklingsparametere som skal måles, ikke beskrives som faglig optimale.

Denne spesifikke support-vektede interpolasjonen er et implementeringsvalg i prosjektet. Ikke kall den en eksakt implementasjon av PPM, Kneser-Ney eller en annen navngitt estimator.

### 8.5 Backoff skal ikke bli skjulte alternative stier

`P(t | h)` er den **samlede** sannsynlighetsvekten for tokenet, inkludert alle kortere kontekster. Generatoren skal ikke legge en egen heap-node for hver backoff-komponent og behandle dem som forskjellige navn.

En overgangsiterator skal levere hvert mulig neste token maksimalt én gang per tilstand med sin samlede vekt. Dette er nødvendig for både korrekt score og kontrollert branching.

Valider at alle fordelinger summerer til 1 innen numerisk toleranse før grammatikk- og lengdefiltrering. Ingen negative, uendelige eller NaN-scorer skal kunne komme fra modellen.

## 9. Hvordan en kandidat får score

For en strukturell tokensti `t1 ... tm` med konkrete pattern-verdier:

```text
path_weight = product_i P(t_i | h_i)
              * product_j Q(value_j | h_j, pattern_j)

path_cost = sum_i -log(P(t_i | h_i))
            + sum_j -log(Q(value_j | h_j, pattern_j))
```

Ta med relevante avslutnings- og grenseoverganger. Et prefiks som ikke er avsluttet er ikke et ferdig vertsnavn.

Bruk `float64` og naturlig logaritme. Ikke legg en vilkårlig lengdebonus eller dividere scoren på antall tokens i første versjon. Det endrer rangeringsmålet og kan bryte begrunnelsen for uniform-cost search.

Alle faktorer skal ligge i intervallet `(0,1]`, og alle kostnadsbidrag skal derfor være ikke-negative. Overganger med null vekt er utilgjengelige.

### Anchors er betingelser, ikke navn vi prøver å gjette

Det kjente suffikset, eksempelvis `customer-12341.example.com`, skal ikke belastes kandidatens score som om modellen måtte ha funnet det. Bare de nye valgene foran suffikset skal få genereringskostnad.

Ved flere anchors brukes lik prior i første versjon. Den felles konstanten `-log(1 / number_of_anchors)` kan utelates i intern sortering, men metadata må beskrive dette. Ikke gi en undersone lavere prioritet bare fordi navnet er langt eller sjeldent i en global ordbok.

### Score er ikke sannsynligheten for DNS-eksistens

Sannsynlighetsvektene beskriver modellens generering, ikke et validert mål for DNS-eksistens. Det er heller ikke automatisk en normalisert fordeling over de endelige unike vertsnavnene: ugyldige stier filtreres, og flere stier kan gi samme streng. Oppgi derfor `cost` / `model_score` i debug-output, ikke `existence_probability` eller `confidence`.

## 10. Flere tokenstier kan gi samme hostname

Dette må håndteres eksplisitt, ikke skjules i en generell dedupliseringsfunksjon.

Eksempel:

```text
[ftp]       -> ftp
[f] [t] [p] -> ftp
```

En literal som inneholder sifre og et ekspandert numerisk pattern kan også produsere samme sluttstreng. Et navn kan dessuten nås fra forskjellige anchors.

### Valgt semantikk i første versjon: beste sti

Definer kandidatens score som kostnaden til den billigste gyldige genereringsstien:

```text
candidate_cost(hostname) = min(path_cost for valid paths yielding hostname)
```

Dette er en **best-path-/Viterbi-lignende rangeringsscore**, ikke summen av vektene til alle mulige segmenteringer.

Når alle stier tas ut av en korrekt uniform-cost-kø i stigende kostnad, er den første fullførte forekomsten av et hostname også dets beste sti. Skriv den ut én gang og hopp over senere forekomster.

Ikke summer tokenstienes vekter etter at output allerede er sendt. En korrekt marginalisering til strengsannsynlighet krever en annen algoritme og er utenfor første leveranse.

### Hva kanonisk tokenisering brukes til

Bruk den deterministiske tokeniseringen til trening, inspeksjon og reproduksjon. `model inspect -text ...` kan vise den kanoniske treningsrepresentasjonen. Dersom en score vises for denne alene, skal den hete `canonical_path_cost`, ikke påstås å være samme som generatorens beste sti.

I første versjon skal man ikke forkaste andre gyldige genereringsstier med en komplisert retokeniseringsregel. Mål antall duplikatstier. En senere begrensning til kanoniske stier er en eksplisitt endring av søkerommet, som må versjoneres og testes.

### Ikke bruk vanlig visited-sett på Markov-tilstanden

Forskjellige strenger kan ha samme siste tre tokens. Dersom man markerer denne konteksten som ferdig besøkt, mister man gyldige kandidater.

Det er lov å cache **fordelingen av neste tokens** per modellkontekst. Det er ikke lov å slå sammen forskjellige utskriftsprefikser bare fordi konteksten deres er lik.

## 11. Best-first / uniform-cost search

Vanlig BFS prioriterer antall steg, mens uniform-cost search prioriterer samlet ikke-negativ sti-kostnad. En prioritetskø passer derfor til rangeringen vi har definert. [R4]

Bruk Go sitt `container/heap` som grunnlag for en min-heap. [R5]

### 11.1 Tilstand

En genereringstilstand trenger minst:

```text
anchor_id
parent/path reference
token history (maksimalt K tokens)
current label construction
completed generated labels
concrete numeric emissions
DNS grammar state
current emitted-byte lengths
new-label count
cumulative cost
stable tie-break identifier
```

Representer gjerne konstruksjonen som parent-pekere eller immutable delte noder fremfor å kopiere hele strengen for hver mulig utvidelse. Ikke lag en ekstremt kompleks arena-allokator før en enkel implementasjon er profilert.

### 11.2 Referansealgoritme

Lag først en liten, eager referanseimplementasjon for tester med minimale modeller:

```text
push one initial state per anchor

while queue not empty and emitted_unique < limit:
    state = pop lowest cost

    if state is complete:
        construct hostname
        validate hostname and target containment
        if not excluded and not already emitted:
            emit hostname
        continue

    for each allowed next token:
        if literal or structural token:
            push child with transition cost
        if numeric pattern:
            for each allowed value in the tiny test model:
                push child with transition cost and value cost
```

Fullførte kandidater skal først skrives ut når de **poppes fra køen**. Ikke skriv ut et EOS-barn direkte i det øyeblikket forelderen utvides: andre kandidater i køen kan ha bedre score.

Referanseimplementasjonen skal ikke brukes ukritisk på store datasett. Den er en korrekthetsoracle for den late versjonen.

### 11.3 Hvorfor uferdige stier kan ligge i samme kø

En uferdig stis nåværende kostnad er en nedre grense for alle fullføringer, fordi resten bare legger til ikke-negative kostnader. Dermed kan uferdige og ferdige noder konkurrere i samme min-heap.

Dette gjelder bare når alle overgangs- og pattern-kostnader faktisk tas med, og ingen skjult rabatt trekkes fra senere. Ikke bruk hele massen til `{N2}` som om den var vekten til hver enkelt konkret verdi.

### 11.4 Late pattern-cursors

Et pattern skal utvides via en rangert iterator, ikke ved å lage alle kombinasjonene på forhånd.

For en forelder med kostnad `g`, en pattern-overgang med sannsynlighet `p` og neste verdi med sannsynlighet `q` er cursor-nøkkelen:

```text
cursor_key = g - log(p) - log(q)
```

Når cursoren poppes:

1. Materialiser nøyaktig det barnet cursoren representerer, med denne kostnaden.
2. Legg barnet i køen. Ikke skriv det direkte ut selv om det nærmer seg en fullføring.
3. Flytt iteratoren til neste verdi.
4. Legg en ny cursor i køen hvis flere verdier finnes.

Nøkkelen til en cursor skal være en gyldig nedre grense for det den fortsatt representerer. Dette er en korrekthetsbetingelse, ikke bare en ytelsesoptimalisering.

Også utgående tokenoverganger kan senere gjøres late med samme prinsipp. Eager iterasjon over et begrenset vokabular er akseptabel i første versjon, men cache de kombinerte overgangsfordelingene slik at backoff ikke beregnes på nytt for hvert identisk history.

### 11.5 Grammatikk og lengdegrenser

En endelig tilstandsmaskin skal håndheve hvor `LABEL_START`, `LABEL_END` og `EOS` er tillatt. Ingen tomme etiketter, doble grensemarkører, bokstavelige punktum inne i en etikett eller uendelige epsilon-sykluser.

Prun ugyldige stier uten å renormalisere alle overgangene etter hver brukerspesifikke lengdegrense. Da beholder overlevende kandidater samme modellscore og relative rekkefølge. De utgjør en filtrert del av modellens søkerom.

Lengdegrensene gjør søket endelig og beskytter mot sannsynlighet-1-sykluser. Bruk både bytes, antall genererte DNS-etiketter og et rimelig tokensteg-tak. Ingen komplett kandidat skal inneholde et uekspandert pattern-token.

### 11.6 Reproduserbarhet

- Sorter modellens neste-tokenvalg stabilt før de settes i heapen.
- Bruk stabil anchor-rekkefølge.
- Ha en deterministisk tie-break ved lik `float64`-kostnad.
- Ikke bruk en epsilon-basert `Less` som kan gi en ikke-transitiv sorteringsrelasjon.
- Ikke stol på iterasjonsrekkefølgen i Go-maps.
- Beregn summer i stabil rekkefølge.

Det er tilstrekkelig at like scorer har en dokumentert deterministisk rekkefølge. Ikke lov global alfabetisk rekkefølge for alle like scorer dersom heap-algoritmen ikke faktisk garanterer det.

## 12. Flere soner og global rangering

### 12.1 Anchor-provider

Bruk et lite grensesnitt, tilpasset repository-ets stil:

```go
type Anchor struct {
    Name   string
    Source string
}

type AnchorProvider interface {
    Descendants(ctx context.Context, root string) ([]Anchor, error)
}
```

For store eller paginerte kilder kan grensesnittet senere bli iteratorbasert. Ikke skjul pagination i en implementasjon som i praksis bare returnerer første side.

Implementer først en filprovider. En fil kan inneholde:

```text
dev.example.com
prod.eu.example.com
customer-12341.example.com
```

Valider hver linje og kontroller at sonen er en ekte etterkommer av root. Sammenlign DNS-etikettgrenser, ikke bare `strings.HasSuffix(name, root)`: `badexample.com` er ikke under `example.com`.

### 12.2 Betydningen av `-subzones`

- Uten `-subzones`: bare root.
- Med `-subzones -zones-file path`: bruk filprovider og inkluder root.
- Med `-subzones` uten fil: bruk reell ZoneDB-provider når den finnes.
- Med `-offline -subzones` uten lokal kilde: tydelig feil, ikke nettverk og ikke stille fallback til root.
- Ugyldige eller utenforliggende anchors: tydelig feil som standard.
- Tomt gyldig resultat: root er fortsatt et gyldig startpunkt, og metadata beskriver at ingen ekstra soner ble funnet.

`zones example.com` viser kjente etterkommersoner. Den skal ikke påstå å returnere alle soner som eksisterer på internett. I første leveranse kan `zones` bruke `-zones-file` som demonstrasjon og test.

### 12.3 Global kø

Legg starttilstander for alle anchors i samme prioritetskø. Hver generert kandidat beholder sin anchor-identitet. Deduplisering skjer på det endelige, normaliserte fullnavnet på tvers av alle anchors.

Ikke generer først 100 000 navn under sone A og deretter sone B. `-limit 10000` skal bety 10 000 kandidater totalt.

I ordbokmodus er fordelingen i utgangspunktet den samme under alle anchors. Eksempelvis vil en høyt rangert `www` kunne komme under flere soner før en lavere rangert kandidat. Det er en forventet konsekvens av lik prior, ikke en feil.

### 12.4 Rettferdig fordeling er en separat policy

Eksakt global score-rangering og en tvungen minimumskvote per sone er ikke det samme målet. Standard skal være global rangering. En eventuell senere `round-robin`-/fairshare-modus skal merkes som en annen scheduler, ikke omtales som eksakt global top-K.

Ikke legg inn skjulte bonuspoeng for små soner eller delvis tømte køer. Ingen minimumsdekning per sone skal loves når kandidatbudsjettet er mindre enn antall anchors.

### 12.5 Ordbokmodell gir ikke sonekontekst

I første versjon starter den indre etikettgeneratoren på nytt for hvert anchor. Den kan altså generere `ftp` under en kjent `customer-12341.example.com`, uten å kunne eller ville generere selve kundeprefikset.

En ren ordbokmodell skal ikke få tokens fra `example.com` tredd inn foran ordet som om det var en språklig sekvens. Kontekst fra DNS-hierarkiet aktiveres først når modellen faktisk er trent på hierarkiske observasjoner, jf. kapittel 19.

## 13. Ressursgrenser og streaming

En best-first-generator kan bruke mye minne selv med et lite endelig outputbudsjett. Det skal derfor finnes separate grenser:

```text
limit                 Unike kandidater som maksimalt skrives ut
max_frontier          Elementer samtidig i heapen
max_expanded          Søkenoder/cursors som maksimalt behandles
max_depth             Nye DNS-etiketter foran hvert anchor
max_label_bytes       Maksimalt 63; kan settes lavere
max_steps             Interne token-/strukturoverganger per sti
max_model_bytes       Modellgrense ved innlesing
max_input_line_bytes  Grense for én inputlinje
```

Forslag til utviklingsstandarder, som skal benchmarkes:

| Parameter | Startverdi |
| --- | --- |
| `limit` | 10 000 |
| `max_frontier` | 250 000 |
| `max_expanded` | 5 000 000 |
| `max_depth` | 1 i ordbokmodus |
| `max_label_bytes` | 63 |
| `max_steps` | 128 i enkeltetikettmodus |
| `max_input_line_bytes` | 4 096 |

Ikke oppgi disse som ytelsesgarantier. Et bevisst endret produksjonsdefault må begrunnes med målinger.

### Når en grense nås

- Oppnådd `limit`: normal fullføring.
- Hele søkerommet tømt før `limit`: normal fullføring med faktisk antall.
- `max_frontier` eller `max_expanded` nådd: stopp med eksplisitt ressursfeil og rapporter hvor mange kandidater som allerede er levert.
- Brukeravbrudd: stopp raskt via `context.Context`.
- Downstream lukker pipen: stopp generatoren og eventuelle iteratorer uten panic, stacktrace eller videre nettverkstrafikk.

I eksakt modus skal man ikke stille kaste de svakeste heap-elementene og fortsette som om output fortsatt var eksakt top-K. Beam search eller truncation er en annen, eksplisitt omtrentlig modus og er ikke nødvendig i første leveranse.

### Output

Bruk buffered output, men flushe med jevne mellomrom så en liten pipe ikke ser ut til å stå stille. Kontroller write-/flush-feil. Langsom downstream skal gi naturlig backpressure, ikke en ubegrenset intern kanal.

Følg eksisterende prosjektkonvensjon for SIGPIPE/EPIPE og exitkoder. Dersom det ikke finnes en konvensjon, dokumenter at en bevisst lukket pipe behandles som et ordinært avbrudd uten støy. Vanlige diskfeil skal fortsatt gi feilstatus.

Ved `-output` anbefales en midlertidig fil i samme mappe og atomisk omdøping ved vellykket fullføring. Ikke erstatt en tidligere komplett fil med en halvferdig fil uten en eksplisitt policy. Behold eventuelt en `.partial`-fil og oppgi dette på stderr.

## 14. Kommandoer og offentlig CLI-kontrakt

Tilpass flagg og feilhåndtering til eksisterende rammeverk, men oppretthold den planlagte syntaksen med flagg etter domenet. Test denne formen uttrykkelig. Ikke anta at en standardparser automatisk aksepterer interspersed flags.

### `model train`

```bash
activedns model train \
  -input words.txt \
  -output local.adns.json.gz \
  -context 3 \
  -vocab-size 2048 \
  -min-pair-support 2 \
  -min-pattern-support 2 \
  -numeric-max-width 3
```

Minimumsfunksjoner:

- Leser lokal fil eller `-input -` fra stdin.
- Trener normalisering, pattern-familier, tokenizer, overgangsmodell og verdifordelinger.
- Lagrer en komplet modell, ikke bare Markov-tellere som krever en separat uversjonert tokenizer.
- Skriver treningsstatistikk til stderr.
- Støtter `-strict` og stabilt seed der et utvalg brukes.
- Ingen nettverkstilgang.

`-vocab-size 2048` er et startforslag for utvikling. Ikke fyll modellen med kunstige tokens hvis færre flettinger oppfyller terskelen.

### `model inspect`

```bash
activedns model inspect -model local.adns.json.gz
activedns model inspect -model local.adns.json.gz -text ftp-prod-04
```

Vis blant annet formatversjon, datakildetype, support-enhet, inputantall, ordforråd, n-gramtellinger, pattern-familier, konfigurasjon og modellfingeravtrykk. Tekstinspeksjon viser tokenisering, slots og eventuelt den kanoniske stiscoren.

Ikke krev tilgang til den opprinnelige ordboken for å inspisere en lagret modell.

### `generate`

```bash
activedns generate example.com -model local.adns.json.gz \
  -offline -limit 10000

activedns generate example.com -model local.adns.json.gz \
  -subzones -zones-file zones.txt -offline -limit 10000

activedns generate -model local.adns.json.gz \
  -words -offline -limit 10000 -output generated-prefixes.txt
```

Kontrakt:

- Domene er påkrevd med mindre `-words` brukes.
- `-words` genererer relative etiketter/prefikser uten domenesuffiks. I første versjon skal dette ikke kombineres med `-subzones`.
- `-offline` forbyr alle nettverkskall, inkludert modelloppdatering.
- `-model` peker på en konkret lokal modell og deaktiverer automatisk modelloppslag.
- `-output` velger fil; ellers stdout.
- `-exclude known.txt` kan brukes til å filtrere allerede kjente fullnavn. Normaliser dem med samme regler. Filtrerte navn teller ikke mot `-limit`.
- `-json` kan gi én JSON-post per kandidat med `hostname`, `anchor`, `cost`, `model_id` og `rank_mode`.
- Vanlig output er én FQDN per linje, uten punktum til slutt og uten banner.

### `zones`

```bash
activedns zones example.com -zones-file zones.txt -offline
```

Før produksjonsadapteren finnes, skal et kall uten lokal kilde feile med en tydelig melding om at ZoneDB-provider ikke er konfigurert/implementert. Ikke returner hardkodede soner som suksess.

### Senere kommandoer

`model update` og eventuelt `model evaluate` implementeres når de respektive fasene er nådd. Ikke annonser flagg eller kommandoer i `--help` som ser ferdige ut, men som bare er TODO-stubber.

## 15. Modellformat og reproduksjon

Første modellformat skal være lett å inspisere og teste: et versjonert JSON-dokument, eventuelt gzip-komprimert som `.adns.json.gz`. En kompakt binærrepresentasjon kan komme etter profilering.

JSON skal inneholde minst:

```json
{
  "format_version": 1,
  "model_kind": "hybrid_token_markov",
  "capabilities": ["single_label", "numeric_patterns"],
  "support_kind": "unique_entry",
  "rank_semantics": "best_path",
  "normalization": {
    "profile": "ascii_hostname_v1",
    "numeric_policy": "supported_families_v1"
  },
  "training": {
    "corpus_kind": "label_dictionary",
    "max_context_tokens": 3,
    "numeric_max_width": 3,
    "tokenizer_kind": "protected_bpe_v1"
  },
  "tokens": [],
  "merges": [],
  "pattern_families": [],
  "transitions": [],
  "context_support": [],
  "pattern_values": [],
  "statistics": {}
}
```

Dette er en strukturskisse, ikke en gyldig trent modell. Den konkrete modellen må ha komplette normaliserings-, smoothing- og grenseparametere.

### Formatkrav

- Stabile token-ID-er og stabil rekkefølge på tabeller.
- Ingen serialisering av vilkårlig Go-objektgraf som låser formatet til interne typer.
- Støttet formatversjon sjekkes før modellen brukes.
- Ukjent required capability eller ukjent token-type gir feil.
- Alle ID-referanser, bredder, tellinger og sannsynlighetsparametere valideres.
- Normalisert korpusfingeravtrykk, konfigurasjon og modellfingeravtrykk skal kunne skilles fra hverandre.
- En endring i tokenisering eller score-semantikk må gi ny modellidentitet; inkompatible endringer krever format-/policyversjon.

### Reproduserbar bygging

Identisk normalisert input og identisk konfigurasjon skal gi identisk modellpayload. Bruk sorterte tabeller, ikke map-rekkefølge. Hold byggetid og lokale filstier utenfor den deterministiske payloaden eller legg dem i separat manifest.

Ved gzip skal tidsstempel og filnavn i headeren være deterministiske. Tester skal sammenligne både strukturelt innhold og bytes for gjentatte kjøringer.

### Sikker innlesing

En modell er data, ikke kode. Ingen regexp-evaluering fra modellen, ingen `eval`, shell-kommandoer eller ekstern prosesskjøring.

Begrens komprimert og dekomprimert størrelse, antall tokens, antall overganger, slotbredder og linjestørrelser. Avvis korrupt JSON og arrays som overskrider konfigurerte grenser før de skaper ukontrollert minnebruk. Streaming input må sjekke feil; `bufio.Scanner` har egne token-/buffergrenser og krever eksplisitt feilbehandling. [R10]

## 16. Tester: korrekthet før store datasett

Alle tester i første leveranse skal kunne kjøres uten nettverk. Bruk små, deterministiske fixtures som ligger i repository-et. Ikke last ned en tilfeldig ordliste som en del av unit-testene.

### 16.1 Input og normalisering

Test minst:

- Tom fil og fil med bare ugyldige linjer.
- CRLF, BOM, tomme linjer og kommentarer.
- Case-normalisering og duplikater i forskjellig rekkefølge.
- En etikett på 63 bytes og en på 64 bytes.
- Ledende/avsluttende bindestrek, underscores, Unicode, braces og punktum i enkeltetikettformat.
- Linje som overskrider parserens buffergrense.
- Read-feil midt i input og write-feil under output.
- Gyldig fullnavn på maksimal wirelengde og ett som overskrider grensen med én byte.
- Ingen stille translitterering eller forkorting.

### 16.2 BPE og tokengrense

Test:

- Lærte flettinger gjenbrukes identisk etter modell-load.
- Pattern-token, bindestrek og DNS-grense blir aldri del av en BPE-fletting.
- Enkelttegn fortsatt finnes som basis.
- Lik parsupport gir deterministisk flettevalg.
- Overlappende par behandles deterministisk.
- Endret rekkefølge på input gir samme modell.
- Små korpus får ikke kunstige tokens bare for å fylle vokabularstørrelsen.

Ikke krev at automatisk BPE alltid lager `ftp` og `prod` som hele tokens i en liten, vilkårlig fixture. Test en håndlaget merge-tabell for eksakt tokenisering, og en separat treningsfixture med tilstrekkelig støtte for selve BPE-algoritmen.

### 16.3 Numeriske mønstre

Test:

- `www-01` og `www-02` kan gi en familie med `{N2}`.
- `www1` og `www01` bruker forskjellig bredde.
- `{N2}` med uniform fordeling har 100 forskjellige verdier, inkludert `00` og `99`.
- Høyere observert støtte gir høyere verdi-rangering.
- Verdi-histogram summeres og normaliseres riktig når ett scope har flere verdier.
- `epsilon = 0` gir ingen uobserverte verdier.
- `epsilon > 0` kan gi uobserverte verdier uten å allokere hele rommet.
- Ett isolert digitspenn blir ikke automatisk en generell familie under `supported-families`.
- Bredde 0 og bredder over støttet maksimum avvises.
- Flere slots har eksplisitt produktkostnad og ingen glemt normaliseringsfaktor.
- `numeric literal` og pattern kan gi samme hostname uten dobbel utskrift.

### 16.4 Markov og sannsynligheter

Lag små modeller der alle verdier kan regnes ut for hånd. Kontroller:

- Summen av neste-tokenvekter er 1 før gyldighetsfiltrering.
- Backoff-komponenter kombineres til én vekt per token.
- Manglende kontekst faller tilbake i riktig rekkefølge.
- Ingen NaN, uendelig eller negativ kostnad.
- EOS-/etikettslutt bidrar til stiscoren.
- Kontekstlengde teller tokens, ikke byte eller tegn.
- Distinkt source-støtte blir ikke forvekslet med gjentatte observasjoner.
- Tellinger som er summer av flere forskjellige utganger bruker riktig nevner.

### 16.5 Uttømmende oracle for top-K

Dette er den viktigste korrekthetstesten for søket.

Lag en liten modell med endelig dybde, få tokens og små pattern-rom. Enumerer **alle gyldige stier** med en enkel rekursiv referanse i testkode, beregn sluttstrenger og kostnader, og grupper per streng med minimumskostnad. Sorter referanseresultatet etter score.

Sammenlign dette mot produksjonsgeneratoren for flere K-verdier. Test både:

1. Eager referansesøk.
2. Lazy pattern-søk.
3. Flere anchors.
4. Alternative tokeniseringer som gir samme streng.
5. Ekskluderte kandidater og lengdepruning.

Ved nøyaktig like scorer kan testen sammenligne korrekt scoregruppe og separat teste deterministisk tie-break. Ikke krev en tilfeldig alfabetisk rekkefølge som ikke er del av kontrakten.

Et nyttig tall-eksempel, med strukturoverganger satt til 1 for enkelhets skyld:

```text
P(www | start) = 0.40
P(ftp | start) = 0.30
P(api | start) = 0.30

P(end | www) = 0.70
P(N1 | www)  = 0.30
P(end | ftp) = 1.00
P(end | api) = 1.00
Q(v | N1)   = 0.10
```

Da er vektene:

```text
ftp:   0.30
api:   0.30
www:   0.28
www0:  0.012
...
www9:  0.012
```

`www` skal altså ikke komme før `ftp` bare fordi overgangen fra START til `www` har størst vekt. Dette fanger både manglende sluttkostnad og for tidlig utskrift.

### 16.6 Feilen med visited-sett

Konstruer to ulike prefikser som ender i samme Markov-historikk. Verifiser at begge kan produsere kandidater. Dette skal være en egen regresjonstest, fordi vanlig graf-Dijkstra med visited per kontekst er feil for denne output-enumereringen.

### 16.7 Ressursgrenser og avbrudd

- Heapgrense gir eksplisitt ufullstendig-kjøring, ikke falsk fullføring.
- Grense på utvidelser stopper søket og etterlater ingen kjørende goroutines.
- Små `limit`-verdier stopper raskt.
- `head`/lukket pipe terminerer uten panic og uten unødvendig arbeid.
- En skrivende outputfil erstattes ikke med korrupt innhold ved feil.
- Outputbegrensning teller unike, faktisk utskrevne navn.
- Samme modell og samme input gir samme kandidatsekvens ved gjentatte kjøringer.
- Modellfil med ukjent versjon, ugyldige ID-er, ugyldig bredde og NaN-parametere avvises.

### 16.8 Anchor- og CLI-tester

- `example.com` inkluderes én gang i `generate`, og bare én gang selv om det finnes i filen.
- `dev.example.com` og `prod.eu.example.com` aksepteres.
- `badexample.com`, `example.com.evil.net` og et helt annet domene avvises.
- Duplikater med ulik case eller avsluttende punktum blir ett anchor.
- `-subzones -offline -zones-file ...` gjør null nettverkskall.
- `-offline` uten nødvendig lokal modell/kilde gir feil, ikke implicit nedlasting.
- Flags etter domenet fungerer som i brukerens eksempler.
- Stdout inneholder ingen bannertekst, fremdrift eller feilmeldinger.
- Eksisterende vanlige ActiveDNS-søk fungerer fortsatt.

## 17. Evaluering: hva ordboktesten kan og ikke kan vise

### 17.1 Utvikling på ordbok

Del korpuset deterministisk i trening, utvikling og test. Dedupliser og normaliser **før** splitten. Tren tokenizer, family-regler og frekvenser bare på treningsdelen. Utviklingssettet brukes til parameterutvalg; testsettet skal ikke brukes om igjen til justering.

Mål minst:

- Coverage@1 000, @10 000 og @100 000 av holdte tilbake ord.
- Andel gyldige kandidatstrenger.
- Andel duplikatstier og duplikatstrenger.
- Tid til første kandidat og tid til K kandidater.
- Antall utvidede noder og maksimal heapstørrelse.
- Peak minne, modellstørrelse og treningsvarighet.

En helt deduplisert ordbok delt på hele ord gir en treningsordliste som per definisjon ikke inneholder de holdte tilbake ordene. At en generator finner noen slike ord mens en ren treningsliste finner null, er **ikke** i seg selv dokumentasjon på bedre DNS-bruteforce.

Dette er en utviklingstest av generalisering, ikke et bevis på produksjonsnytte. Skriv det i evalueringsrapporten.

### 17.2 Sammenlign enkle ablasjoner

Evaluer under samme kandidat- og ressursbudsjett:

```text
A: karaktertokens, ingen lærte delord
B: tegn + BPE-delord
C: tegn + BPE-delord + numeriske patterns
D: forskjellige kontekstlengder for C
```

Målet er å se om hvert lag gir målbar nytte. Ikke behold en komplisert variant bare fordi eksemplene ser plausible ut.

Et lite startgrid kan være kontekst 2/3/4 og vokabular 512/2048/8192. Ikke kjør et stort hyperparametersøk før korrekthets- og streamingtestene er grønne.

### 17.3 Familie-split og variantutfylling er ulike tester

En test som trener på `web-01` og evaluerer `web-02` må beskrives som utfylling av en kjent familie. En test som holder hele `web-{N2}`-familien utenfor, evaluerer noe annet.

Rapporter disse separat. Ikke bruk resultater fra variantutfylling som om modellen hadde lært nye strukturer på tvers av ukjente navnefamilier.

### 17.4 Senere evaluering på DNS-data

Splitt på registrerbart hoveddomene, ikke på tilfeldige DNS-poster. Da kan man sammenligne genererte kandidater med en faktisk observerte-frekvensliste fra andre domener under samme kandidatbudsjett.

Skille mellom:

- Treffer navn som allerede finnes i et holdout-snapshot.
- Finner nye DNS-navn ved separat kontrollert validering.
- Treffer wildcard-svar eller andre ikke-bekreftede observasjoner.

Manglende treff i ActiveDNS-datasettet er ikke et bevis på at en kandidat ikke finnes. Offline-evaluering må derfor omtales som dekning av kjente observasjoner, ikke automatisk som full precision/recall for internett.

DNS-validering skal ikke legges inn i `generate` for å gjøre evalueringen enklere. Hold evaluerings-/valideringsjobben separat.

## 18. Skalering til et stort ActiveDNS-korpus

Første versjon må være korrekt på en lokal ordbok. Samtidig skal kjernen ikke tvinge hele fremtidige DNS-databasen inn i RAM.

### 18.1 Tren på normaliserte data, ikke hver RR-observasjon

Separat eksport-/preprosesseringsjobb skal:

1. Velge observasjonsvindu og relevante navnefelt.
2. Normalisere navn og utlede registrerbar scope etter en versjonert policy.
3. Deduplisere gjentatte navn og features innen scope.
4. Produsere et strømbart, lokalt mellomformat.
5. Levere manifest med antall scopes, navn, tidsvindu og policyversjoner.

`activedns model train` skal ikke inneholde hardkodede SQL-spørringer, produksjonscredentials eller avhengighet til en bestemt databaseserver.

### 18.2 Støtte for features krever faktisk deduplisering

Hvis man har aggregerte tellinger per navn, kan man ikke alltid rekonstruere eksakt distinkt domenestøtte for et BPE-par eller en Markov-overgang. Flere forskjellige navn kan komme fra samme domene og inneholde samme feature.

Ikke summer `domain_count(label)` for alle labels og kall resultatet `domain_count(feature)`. Behold scope-identitet gjennom feature-uttrekket, eller bruk et eksplisitt merket estimat.

En skalerbar eksakt løsning er sortering/reduksjon av nøkler:

```text
(scope_id, feature_id) -> unique -> count per feature_id
```

Det kan implementeres som ekstern sortering med midlertidige filer og k-way merge. En deterministisk in-memory-versjon er referansen. Ikke implementer et distribuert beregningsrammeverk som del av CLI-et bare for å komme i gang.

HyperLogLog eller andre tilnærminger kan vurderes senere. Terskler rundt lave X-verdier og reproduksjon må da behandles eksplisitt; en tilnærmelse er ikke et eksakt antall domener.

### 18.3 BPE trenger ikke trenes på hver DNS-observasjon

Lær tokenizer på et deterministisk, scope-balansert utvalg eller et avgrenset aggregert korpus. Frys tokenizer, og tell deretter Markov- og pattern-features over hele den valgte eksporten.

Utvalget skal ikke være de første N radene fra en database eller fil. Bruk stabil hashing/seed og en dokumentert utvalgsregel, gjerne med et tak på bidrag per scope.

Lagre utvalgsmetoden i metadata. En tilfeldig ny tokenizer for hver kjøring uten kontroll på seed er uakseptabelt.

### 18.4 Kompakt modell etter profilering

Mulige optimaliseringer, i denne rekkefølgen:

1. Interning av literalstrenger og kompakte token-ID-er.
2. Sorterte kompakte overgangstabeller og begrenset cache for kombinerte backoff-fordelinger.
3. Delte parent-noder i generatoren.
4. Lazy neste-tokeniteratorer.
5. Et dokumentert binærformat dersom JSON blir en reell flaskehals.

Ikke introduser en proprietær pakkings- eller automatteknikk før profilering viser behovet. API-kontrakten for modellen skal være uavhengig av lagringsformatet.

## 19. Senere: flere DNS-nivåer i samme tokenmotor

Denne fasen skal ikke aktiveres ved å gjenta en vanlig ordbok flere ganger. Den trenger faktiske relative prefikser eller et eksplisitt syntetisk hierarkikorpus for tester.

### 19.1 Riktig retning

Fjern det registrerbare hoveddomenet i eksportlaget. Vend rekkefølgen på DNS-etikettene, men behold tegn-/tokenrekkefølgen **inne i hver etikett**.

```text
api.prod.eu.example.com

Relativt navn: api.prod.eu
Genereringsrekkefølge: eu -> prod -> api
```

En tokenstrøm kan være:

```text
BOS
LABEL_START [eu] LABEL_END
LABEL_START [prod] LABEL_END
LABEL_START [api] LABEL_END
EOS
```

Den samme hybridmotoren kan dermed modellere både ord/tegn/patterns inne i en etikett og overganger over eksplisitte etikettgrenser. Man trenger ikke en ny separat tilfeldig ordgenerator for hierarkiet.

### 19.2 Anchor-kontekst

Når `prod.eu.example.com` er kjent, kan den relative kjente delen `eu -> prod` mates inn som **betingelse**. Den skal ikke genereres på nytt eller belastes stiscoren.

Første genererte etikett legges foran anchor. En fortsettelse `api` blir derfor `api.prod.eu.example.com`, ikke `prod.eu.api.example.com`.

Bruk bare kjente relative etiketter innenfor den valgte scope-/anchor-konteksten. Registrerbart domene og TLD skal ikke automatisk bli globale språkfeatures som dominerer modellen.

For ukjent eller tynt støttet kontekst brukes den vanlige normaliserte backoffen. Ikke fjern sjeldne etiketter og lim de gjenstående sammen til falske naboforhold.

### 19.3 Begrenset tokenkontekst er fortsatt begrenset

En tokenmodell med kontekst 3 husker bare tre tokens. En lang etikett eller flere grensemarkører kan fortrenge informasjon fra en tidligere DNS-etikett. At modellen har blandede tokens gir ikke automatisk full hierarkisk hukommelse.

Mål dette. Senere kan sidekontekst fra tidligere hele etiketter eller en faktoriseringsmodell vurderes, men det er en eksplisitt modellutvidelse. Ikke påstå at første tokenmodell allerede har lært alle avhengigheter mellom `eu`, `prod` og `api`.

### 19.4 Capability og feiloppførsel

Modellen skal ha en capability for lært flernivågenerering. Hvis brukeren ber om `-max-depth 3` med en ren ordbokmodell, skal klienten gi en forklarende feil i stedet for å lage vilkårlige tredoble kombinasjoner.

`max_depth` teller nye etiketter foran anchor. Kjente etiketter i anchor teller ikke mot denne grensen. Fullnavnets wirelengde gjelder fortsatt.

Legg til tester for reversering av etiketter, seed uten kostnad, nye nivåer, global deduplisering og overlappende anchors.

## 20. Senere: ZoneDB, modellnedlasting og topplister

### 20.1 ZoneDB-adapter

Bruk faktisk API-kontrakt fra eksisterende kode eller eksplisitt levert dokumentasjon. Denne planen definerer ikke et oppdiktet HTTP-endepunkt. Dersom API-kontrakten ikke finnes, fullfør filprovider og tester; dokumenter produksjonsadapteren som uferdig.

Adapteren skal håndtere:

- Timeout, kansellering og begrenset antall retries.
- Pagination og deteksjon av gjentatt cursor.
- Domenegrensevalidering og deduplisering av svar.
- Maksimalt antall anchors med eksplisitt feil/trunkeringsstatus.
- Forskjell på et tomt resultat, nettverksfeil og ufullstendig datasett.
- Ingen API-token som nytt obligatorisk produktkrav dersom tjenesten ikke krever det.

Et kjent-delegering-oppslag er ikke en garanti for at sonen fortsatt fungerer. Kandidatgeneratoren skal ikke forsøke å verifisere det ved skjulte DNS-oppslag.

### 20.2 Modellcache og publisering

Implementer lokal modell-load først. Deretter `model update` mot en faktisk konfigurert modellkilde.

Et manifest bør inneholde modell-ID, formatversjon, capabilities, størrelse, SHA-256 og download-lokasjon. SHA-256 beskytter mot utilsiktet feil og inkonsistens med manifestet; et manifest hentet fra samme kompromitterte kilde er ikke uavhengig autentisering. Ikke kall dette en signert modell uten faktisk signaturverifisering.

Bruk HTTPS for den vanlige distribusjonen, kontroller størrelser før og under nedlasting, skriv til midlertidig fil og flytt atomisk til cache etter validering. Ikke overskriv siste gyldige modell med en korrupt nedlasting.

Versjonerte modeller skal kunne beholdes og gjenbrukes eksplisitt. En lokal `latest`-peker kan brukes som bekvemmelighet. En gitt modell-ID skal ikke senere få annet innhold.

En vanlig `generate` med allerede cached modell trenger ikke sjekke nettverket hver gang. En modelloppdatering trenger ingen opplysninger om måldomenet. `-offline` skal gjelde også cache-manager og update-kode.

### 20.3 Ingen utilsiktet innsending

Denne implementeringen skal ikke rapportere kandidatnavn eller funn tilbake til ActiveDNS. En tidligere diskutert `contribute`-funksjon er et separat, eventuelt senere prosjekt med eksplisitt samtykke. Den skal ikke legges inn som default eller skjult del av modellen.

Ikke logg måldomener i modellnedlastingskode, analytics eller crash-telemetri. Feillogger skal ikke inneholde hele inputfiler.

### 20.4 Registrerbar scope og PSL

Den senere DNS-eksporten skal bruke prosjektets valgte policy: registrerbart hoveddomene basert på **ICANN-delen** av Public Suffix List. Dette er en policy for statistisk deduplisering, ikke en sikker eierskapsklassifisering.

Eksempler på ønsket adferd:

```text
ftp.a.example.com       -> example.com
ftp.b.example.com       -> example.com
ftp.a.example.co.uk     -> example.co.uk
```

En delegert kundesone skal ikke automatisk bli et nytt uavhengig scope. Hele poenget er å unngå at én leverandørs kundestruktur gir ubegrenset støtte til samme feature.

Versjoner PSL-snapshot og bruk korrekt wildcard-/exception-behandling. Ikke erstatt dette med de to siste etikettene. Go-pakken `publicsuffix` skiller blant annet mellom ICANN- og private suffixer, men vanlig bruk av `EffectiveTLDPlusOne` er ikke i seg selv en komplett spesifikasjon av en ICANN-only-policy. Verifiser den valgte implementeringen mot et filtrert snapshot og tester. [R11] [R12]

Denne funksjonen er ikke en blocker for ordbokfasen.

### 20.5 Månedlige observerte og genererte lister

Hold to produkter adskilt:

```text
observed-top-1000.txt        Observerte etiketter rangert etter scope-støtte
observed-top-10000.txt
observed-top-100000.txt
observed-top-1000000.txt

generated-top-1000.txt       Modellgenererte kandidater rangert etter stiscore
generated-top-10000.txt
generated-top-100000.txt
generated-top-1000000.txt
```

Genererte navn skal ikke presenteres som observerte. En observerte-liste krever ikke Markov-generering. Begge kan publiseres med samme månedlige release, men med forskjellige metadata.

For observerte lister er X et minimumskrav til antall forskjellige hoveddomener. Topplistens størrelse er et maksimum; ikke fyll på med lavstøtte-etiketter for å nå én million.

For genererte lister styrer modellens støtteterskler trening, mens selve output kan inneholde nye kombinasjoner. Ikke krev at en ny generert kandidat allerede skal ha X observerte forekomster.

De mindre listene skal være prefikser av den største listen fra samme genereringskjøring. Generer og dedupliser én gang og skriv avskjæringer ved de ønskede antallene. Ikke tren eller sample separat for hver listestørrelse.

## 21. Implementeringsfaser og leveranser

### Fase 0 - Kartlegg eksisterende CLI og lås kontrakten

Leveranser:

- Finn faktisk kommandotre, Go-versjon, logging/output-konvensjoner og testoppsett.
- Kjør eksisterende tester og dokumenter baseline.
- Legg til passende kommandonoder uten å endre eksisterende query-oppførsel.
- Opprett de små fixturefilene og grunnleggende input-/outputtester.
- Dokumenter eventuelle avvik mellom repository-et og denne planen.

Ferdig når: eksisterende CLI fungerer som før, nye grensesnitt er navngitt, og den videre implementeringen har et testbart hjem i repository-et.

### Fase 1 - Korrekt liten genereringskjerne

Leveranser:

- Typede tokens, strukturtilstander og hostname-validering.
- Håndlagde minimale modeller.
- Eager uniform-cost-generator i testskala.
- Best-path-score og global deduplisering.
- Uttømmende oracle som sammenligner top-K.
- Kandidatoutput til writer uten kommandologikk inni modellen.

Ferdig når: alle små modeller gir samme unike, rangerte kandidater som oracle, inkludert sluttsannsynlighet og alternative tokenstier.

Dette er en intern milepæl. Ikke lever bare en håndkodet karaktermodell som sluttprodukt.

### Fase 2 - Ordboktrening, BPE og numeriske patterns

Leveranser:

- Strømbar ordbokparser med deterministisk deduplisering.
- Numerisk familieanalyse med fast bredde og ledende nuller.
- Beskyttet BPE-trening og stabil tokenizer.
- Support-baserte n-gramtellere og normalisert backoff.
- Pattern-verdifordelinger med eksplisitt smoothing.
- `model train` og `model inspect`.

Ferdig når: en lokal ordbok faktisk gir en hybridmodell som kan generere nye kombinasjoner uten at ord som `ftp` eller `prod` er hardkodet.

### Fase 3 - Lagret modell og effektiv rangert output

Leveranser:

- Versjonert modellformat og validering ved load.
- Round-trip- og determinismetester.
- Lazy pattern-cursors som matcher eager oracle.
- Ressursgrenser, kansellering og trygg pipehåndtering.
- `generate`, `-words`, `-limit`, `-output`, `-exclude` og debug-JSON.

Ferdig når: modellen kan trenes i én prosess, lastes i en annen og strømme identiske kandidater uten adgang til treningsfilen.

### Fase 4 - Anchors og lokal ZoneDB-simulering

Leveranser:

- Filbasert anchor-provider.
- `zones ... -zones-file ...`.
- `generate ... -subzones -zones-file ... -offline`.
- Global kø, target containment og deduplisering på tvers av anchors.
- Eksplisitt feil for manglende produksjonsprovider.

Ferdig når: kjente sjeldne kundesoner kan brukes som startpunkter uten at deres labels trenger å være genererbare i modellen.

### Fase 5 - Evaluering, dokumentasjon og klar første release

Leveranser:

- Ablasjonstester og repeterbar evalueringskommando eller intern harness.
- Benchmarks med oppgitt maskinvare, korpusstørrelse og config.
- Brukseksempler, forklaring av score og begrensninger i README/help.
- Alle relevante tester og eksisterende regresjonstester grønne.
- Ingen nettverksavhengighet for trening eller offline-generering.
- En kort implementeringsrapport med kjent gjenværende arbeid.

Ferdig når: en annen utvikler kan kjøre den komplette offline-flyten fra README med en egen ordbok og få fungerende kandidatoutput.

**Fasene 0-5 er det første implementeringsoppdraget.**

### Fase 6 - Reell datakilde og produksjonskoblinger

Gjøres etter at input-/API-kontraktene finnes:

- Adapter for normalisert scoped DNS-eksport.
- Eksakt deduplisering per registrerbar scope.
- Reell ZoneDB-provider med pagination og tester mot avtalte fixtures.
- Modellmanifest, update og cache.
- Produksjonskorrekte terskler og månedlige releases.

Ikke implementer en fiktiv databaseeksport eller API-kontrakt for å krysse av denne fasen.

### Fase 7 - Hierarkisk trening og videre optimalisering

- Trening på faktiske relative prefikser.
- DNS-etiketter høyre-til-venstre, tokens inne i etiketter venstre-til-høyre.
- Betinget generering under kjente anchors.
- Flere nye nivåer i samme tokenmotor.
- DNS-basert sammenligning med frekvenslister på helt utelatte hoveddomener.
- Vurder bedre tokenizer, korrelerte pattern-slots, lettere modellformat og avanserte søkegrenser bare etter målinger.

## 22. Konkret demo og akseptansesjekk

Lag en liten, syntetisk fixture for funksjonstesting. Den skal ikke beskrives som reelle ActiveDNS-data.

`testdata/words.txt` kan inneholde blant annet:

```text
ftp
ftp-prod
ftp-test
api
api-prod
api-test
www
www-01
www-02
www-04
web-prod-01
web-prod-02
web-test-01
web-test-02
mail
mail1
mail2
backup
backup-prod
backup-test
```

`testdata/zones.txt`:

```text
dev.example.com
prod.eu.example.com
customer-12341.example.com
```

Akseptanseflyt:

```bash
activedns model train \
  -input testdata/words.txt \
  -output /tmp/activedns-test.adns.json.gz \
  -context 3 -vocab-size 128 -numeric-max-width 3

activedns model inspect -model /tmp/activedns-test.adns.json.gz

activedns generate example.com \
  -model /tmp/activedns-test.adns.json.gz \
  -subzones -zones-file testdata/zones.txt \
  -offline -limit 100 \
  -output /tmp/activedns-candidates.txt

activedns generate -model /tmp/activedns-test.adns.json.gz \
  -words -offline -limit 100
```

Disse kommandoene er den **tiltenkte** kontrakten. Den implementerende AI-en skal oppdatere dokumentasjonen dersom faktisk kommandonesting må avvike av hensyn til eksisterende CLI, men ikke endre meningen eller pipe-egenskapene.

Akseptansesjekk:

- [ ] CLI-et bygger med prosjektets eksisterende Go-verktøykjede.
- [ ] Eksisterende søk og releasetester er ikke ødelagt.
- [ ] `model train` tar en vanlig ordbok, ikke et påkrevd DNS-databaseskjema.
- [ ] Modellen inneholder både enkelttegn, lærte delord og numeriske patterns når korpuset støtter det.
- [ ] Ingen produksjonsord som `ftp` og `prod` er hardkodet for å få demoen til å se riktig ut.
- [ ] `{N2}` beholder bredde og støtter ledende nuller.
- [ ] Pattern-score og sluttkostnad tas med i kandidatens kostnad.
- [ ] Lazy generator matcher uttømmende oracle på små modeller.
- [ ] Beste-sti-semantikk er dokumentert; marginal strengsannsynlighet loves ikke.
- [ ] Output er unik, gyldig og i riktig score-rekkefølge frem til en eventuell eksplisitt ressursstopp.
- [ ] Samme modell og input gir samme output.
- [ ] `-limit` gjelder globalt på tvers av anchors.
- [ ] En lokal fil med undersoner fungerer uten nettverk.
- [ ] Ingen oppdiktet ZoneDB-implementasjon presenteres som ekte.
- [ ] `-offline` er verifisert med en test som feiler ved ethvert nettverksforsøk.
- [ ] `generate` resolver ingenting og rapporterer ingenting tilbake.
- [ ] Stdout kan pipes direkte til et annet verktøy.
- [ ] Ukjent modellversjon, feil data og overskredne ressursgrenser gir kontrollerte feil.
- [ ] Første leveranse kan brukes uten noen implementert ActiveDNS-eksport.

## 23. Feller den implementerende AI-en spesielt skal unngå

1. **Bygge en ren karaktermodell og erklære hybridmodellen ferdig.** Karaktermodellen er en nyttig baseline, ikke hele oppdraget.
2. **Lage en statisk liste med `ftp`, `www`, `prod` og noen tallregler.** Vokabular og frekvenser skal læres fra input.
3. **Tokenisere pattern-syntaksen som vanlig tekst.** `{N2}` er ett typet token.
4. **Gi hver tallverdi hele patternets sannsynlighetsmasse.** Konkret verdi må ha egen normalisert emissionsvekt.
5. **Skrive ut kandidaten før EOS-kostnaden er sammenlignet med resten av køen.** Fullføringer skal poppes, ikke bare oppdages.
6. **Bruke `visited[history]` som i en korteste-vei-søker.** Ulike prefikser med lik historie må beholdes.
7. **Kalle beste tokensti for summert sannsynlighet til hele strengen.** Dette er forskjellige rangeringsmål.
8. **La en ordbok late som den inneholder DNS-scope-frekvenser eller hierarki.** Kilde- og capability-metadata må være sanne.
9. **Summere navnefrekvenser og kalle dem eksakt distinkt domenestøtte for delstrenger.** Scope-overlapp må dedupliseres.
10. **Fjerne sjeldne mellomlabels og lage nye naboforhold.** Dette forfalsker hierarkidata.
11. **Normalisere tilfeldige IDs til et populært wildcard og stole på X-filteret.** Abstraksjonen kan fjerne selve sjeldenheten filteret trenger.
12. **Skjult beam-pruning med påstand om eksakt top-K.** Ressursstopp skal være eksplisitt.
13. **Gi store kundesoner en ekstra straff fordi kjente labels er sjeldne.** Seed/anchor er allerede kjent og skal ikke gjettes på nytt.
14. **Ha bannere eller modellstatus på stdout.** Det ødelegger pipen.
15. **Bygge hele systemet rundt en ennå ikke definert databaseeksport eller API.** Offline-kjernen skal leveres først.

## 24. Forventet rapport fra den implementerende AI-en

Når implementeringen leveres, rapporter kort og konkret:

- Hvilke faser som er fullført, og hvilke som ikke er det.
- Faktiske nye/endrede kommandoer og hvordan offline-demoen kjøres.
- Hvilke tester som ble kjørt, og deres faktiske resultat.
- Benchmarkresultater med korpus, maskinvare og konfigurasjon.
- Eventuelle bevisste avvik fra planen og hvorfor de var nødvendige.
- Kjente begrensninger uten å presentere dem som ferdige funksjoner.

Ikke oppgi tester som vellykkede uten å ha kjørt dem. Ikke hevde bedre DNS-dekning basert på en ordbokdemo. Ikke skjul manglende API-tilgang bak et hardkodet eksempel.

## 25. Referanser og skillet mellom kilder og prosjektvalg

Kildene nedenfor dokumenterer grunnmekanismer, verktøykontrakter og DNS-regler. De foreskriver ikke ActiveDNS-arkitekturen i denne planen. Valg av støttevekting, terskler, modelleringsscope, CLI-semantikk, defaultverdier og faser er prosjektets foreslåtte implementeringskontrakt.

**[R1] Sennrich, Haddow og Birch: Neural Machine Translation of Rare Words with Subword Units.** Primærkilde for subword-/BPE-tilnærmingen. HTML-side med publikasjonsinformasjon og sammendrag: `https://aclanthology.org/P16-1162/`.

**[R2] Forfatternes subword-nmt-implementasjon.** Referanse for læring og anvendelse av rangerte BPE-flettinger; ikke en påkrevd dependency: `https://github.com/rsennrich/subword-nmt` og `https://github.com/rsennrich/subword-nmt/blob/master/subword_nmt/learn_bpe.py`.

**[R3] NLTK, nltk.lm.** Referanse for n-gram-kontekst, MLE og interpolerte språkmodeller: `https://www.nltk.org/api/nltk.lm.html`.

**[R4] UC Berkeley CS188, Uninformed Search.** Referanse for BFS, uniform-cost search og prioritetskø med ikke-negative kostnader: `https://inst.eecs.berkeley.edu/~cs188/textbook/search/uninformed.html`.

**[R5] Go, container/heap.** Standardbibliotekets heap-kontrakt: `https://pkg.go.dev/container/heap`.

**[R6] RFC 2181, section 11.** Skillet mellom generelle DNS-labels og applikasjoners navnerestriksjoner: `https://www.rfc-editor.org/rfc/rfc2181.html#section-11`.

**[R7] RFC 1035, sections 2.3.4 og 3.1.** Etikettgrenser, wireformat og navnelengde: `https://www.rfc-editor.org/rfc/rfc1035.html`.

**[R8] RFC 1123, section 2.1.** Vertsnavnetiketter som begynner med bokstav eller siffer: `https://www.rfc-editor.org/rfc/rfc1123.html#section-2.1`.

**[R9] ProjectDiscovery, dnsx.** Dokumentert pipe-/stdin-bruk og CLI-parametere: `https://docs.projectdiscovery.io/opensource/dnsx/running` og `https://docs.projectdiscovery.io/opensource/dnsx/usage`.

**[R10] Go, bufio.** Buffer-/scanner-grenser og eksplisitt feilkontroll: `https://pkg.go.dev/bufio`.

**[R11] Public Suffix List.** Listekilde og vedlikehold: `https://publicsuffix.org/list/`.

**[R12] Go, golang.org/x/net/publicsuffix.** API for public suffix og registrerbar domeneavledning: `https://pkg.go.dev/golang.org/x/net/publicsuffix`.

Referansene ble kontrollert ved utarbeidelsen av planen. Verifiser bibliotekversjoner, API-kontrakter og prosjektets faktiske dependencies ved implementering. Ikke oppgrader prosjektets Go-versjon bare fordi en dokumentasjonsside viser en nyere versjon.

---

## Kort oppdragssammendrag

Bygg først en gjennomtestet, lokal Go-generator som trener på en vanlig ordbok. Bruk én Markov-modell over ord/delord, enkelttegn og typede numeriske patterns. Ranger fullførte kandidater med korrekt best-first-søk, og støtt lokale anchors og ren pipe-output. Hold produksjonsdata, ZoneDB og hierarkisk DNS-trening bak klare grenser slik at de kan kobles på senere uten å skrive generatoren på nytt.
