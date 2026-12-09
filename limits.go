package runatal

// Contract limits (schema 1.1). See doc/contract.adoc, "Snapshot contract", "Text handling" and Appendix A.6.
const (
	maxManifestBytes = 16 << 10 // 16 KiB
	maxPayloadBytes  = 16 << 20 // 16 MiB
	maxJSONDepth     = 32

	maxConcepts             = 10_000
	maxLookupEntries        = 100_000 // after derivation
	maxSources              = 20_000
	maxLabelsPerConcept     = 64 // preferred, alternative and hidden labels together
	maxAnchorsPerConcept    = 16
	maxExamplesPerLabel     = 16
	maxNoteBytes            = 8_192 // a definition or a scope note
	maxEntriesPerForm       = 256   // lookup entries per normalised form
	maxWeight               = 1_000 // observed and editorial weights are 0..maxWeight
	maxDisplayBytes         = 1_024 // source titles, URIs, standard names
	maxDocumentationBytes   = 1_024 // a standard's documentation link, JSON-encoded without the quotes
	maxPointersPerName      = 8     // eligible standard bundles per normalised name
	maxFactIDBytes          = 512   // concept, label, example, source, standard and entry IDs
	maxQueryIDBytes         = 64    // perspective and context IDs
	maxLanguageTagBytes     = 35
	maxObjectKeyBytes       = 1_024
	maxQueryContexts        = 8
	maxTermBytes            = 256
	maxTermRunes            = 128
	maxTermTokens           = 16
	maxPhraseBytes          = 4_096
	maxPhraseRunes          = 2_048
	maxPhraseTokens         = 256
	maxMeaningBytes         = 2_048 // a suggestion's meaning; its example has the phrase limits
	maxMeaningRunes         = 1_000
	maxMeaningTokens        = 256
	maxLemmaForms           = 16 // combinations kept after each token
	sha256HexLen            = 64
	supportedSchemaMajor    = 1
	minimumSequence         = 1
	minimumPayloadByteCount = 1
)
