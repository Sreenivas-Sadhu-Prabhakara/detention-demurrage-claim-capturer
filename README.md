# Detention & Demurrage Claim Capturer

Log gate-in and gate-out for every loading and unloading stop with the time, the device's position and a photo. The tool works out how far each stop ran past the free time in your contract and produces a numbered detention claim statement, ready to send.

Part of **[Open MSME](https://sreenivas-sadhu-prabhakara.github.io/openmsme/)**: free, open-source tools for micro and small businesses in India and the Philippines.
Explainer: <https://sreenivas-sadhu-prabhakara.github.io/detention-demurrage-claim-capturer/>

## What it does

Trucks wait hours at loading and unloading points. Detention for that waiting is usually owed under the contract, but it rarely gets claimed. Nobody logged the in and out times, and nobody can prove them. This tool covers that gap:

- **Gate log.** Pick the stop, attach a photo (the gate pass, a weighbridge slip, the truck at the gate) and log it. The time comes from the clock at that moment and the position from the browser. The photo is stored under its SHA-256, and the hash is written on the gate record. You can type in a time later, but the claim then marks it as typed.
- **Clock board.** Every stop and its status: not arrived, clock running (with the time free time ends and the amount built up so far), within free time, detention owed, or forfeited for arriving late.
- **The contract, exactly as agreed.** Free time at loading and at unloading. Billing unit and grace on a part unit. Stepped rates. A cap per stop. The clock can start at gate-in or at the appointment, whichever is later. A truck that arrives late can forfeit detention, and a claim window can be set. All of these are set per party. For container yards there is a **calendar-day** basis: free days, then a charge per day, counting the days at both ends.
- **Excluded time.** Time caused by the carrier, such as a breakdown or a missing driver, comes off the clock. Overlapping exclusions are merged, so the same breakdown is never deducted twice.
- **Proof grade.** Each stop is graded strong, fair or weak, with every gap named: no photo, no position, time typed in days later, position outside the geofence around the site, gate-in and gate-out far apart.
- **Claim statement.** Pick a party and a gate-out period, preview the draft, then issue it. Issuing numbers the claim (for example `SDT-2026-0001`), freezes a copy of the statement and locks its stops. A stop cannot be claimed twice, and the evidence behind a sent claim cannot be edited. The output is a printable statement with the gate photos, a CSV, and a short covering message. You then record payments: part-settled, settled, rejected, or void. Voiding a claim frees its stops.

Money is held in integer paise or centavos throughout. Tax is rounded half up to the minor unit.

## Who it's for

Fleet owners, transport contractors, 3PLs and container hauliers in India and the Philippines. Typically a supervisor or dispatcher logs the gate, and the office raises claims at month end.

## The named rules it implements

| Rule | Source | How the tool treats it |
| --- | --- | --- |
| Truck detention and free time | Your contract with the customer (rate agreement, PO, transport contract), governed generally by the Indian Contract Act, 1872 and the Civil Code of the Philippines (Republic Act No. 386), Art. 1159: obligations arising from contracts have the force of law between the parties | No default rate, free time or window. You enter your own clause per party |
| Port / ICD / CFS demurrage (IN), e.g. CONCOR yards, major port scales of rates | The yard or port operator's published tariff | Calendar-day basis with free days and stepped per-day rates that **you enter from the current tariff**. No tariff figure is shipped |
| Port and terminal storage (PH) | The terminal operator's published tariff | Same as above |
| Tax on the claim (GST / VAT) | Depends on your service and registration | A per-contract rate that is a user parameter labelled **check current rules**. Defaults to 0 |

## Install and run

Requires Go 1.25 or later. Standard library only.

```sh
git clone https://github.com/Sreenivas-Sadhu-Prabhakara/detention-demurrage-claim-capturer
cd detention-demurrage-claim-capturer
go build -o detention-demurrage-claim-capturer .
./detention-demurrage-claim-capturer                     # http://127.0.0.1:8080
./detention-demurrage-claim-capturer -addr 127.0.0.1:8155 -data ~/detention.json

gofmt -l . && go vet ./... && go test ./...
```

Data is one JSON file (`-data`, written atomically, mode 0600) plus a `<data file>.photos/` folder. Back up both. The tool makes no outbound network connection.

Layout: `internal/detention/` holds the pure logic (money, contract and trip model, clock computation, proof checks, statements) and its tests. `store.go` is the JSON file and photo store. `server.go` is the JSON API and the statement page. `web/` is the embedded interface. `docs/` is the Pages explainer.

## Scope and accuracy

- **It holds no rates.** Free time, rates, caps, claim windows, port and yard tariffs and tax rates are all things you enter. The figures in the docs are worked examples, not a tariff.
- **It only knows what was logged.** It cannot prove a time it was not given. A typed time is accepted but graded as weaker evidence.
- **Position from the browser.** Browsers only provide geolocation on `localhost` or over https. If you expose the tool to phones on your network over plain http (`-addr`), gates are logged without a position and graded accordingly. There is no built-in TLS.
- **Calendar-day basis.** Days are counted in the time zone each gate time was recorded in. Excluded periods are listed on the statement but **not deducted** on this basis. If your tariff excludes whole days, adjust the free days.
- **Free time is per stop**, not pooled across a trip. A contract that pools loading and unloading free time is not modelled.
- **Late-arrival forfeit** removes the whole stop's detention when gate-in is later than the appointment by more than the set minutes. Partial-forfeit clauses are not modelled.
- **Not a tax invoice or official receipt.** The statement supports a claim. If your customer needs a GST tax invoice or a BIR-registered invoice, issue it from your billing system.
- **Not legal advice.** It sends nothing and enforces nothing.

## Licence

MIT. See [LICENSE](LICENSE).
