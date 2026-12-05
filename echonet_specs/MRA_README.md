# ECHONET Lite Reference Data

## Machine Readable Appendix (MRA)

The MRA contains the official, machine-readable definitions of standard ECHONET Lite device classes and their properties (EPCs). It is published by the ECHONET Consortium.

- **Download:** https://echonet.jp/spec_mra_rr3/
- Extract to `echonet_specs/MRA_v1.4.0/` (or the appropriate version directory) for local spec authoring and verification.
- The MRA dataset is **not** included in this repository due to copyright; `echonet_specs/MRA_*/` is gitignored.

## Manufacturer Codes (`manufacturer_codes.csv`)

- **File:** `echonet_specs/manufacturer_codes.csv`
- **Source:** Official ECHONET Consortium *List of issued Member ID / Manufacturer code* (March 18, 2026), published at https://echonet.jp/spec-en/.
- Used as the reference source for `internal/echonet/manufacturers.go`.
