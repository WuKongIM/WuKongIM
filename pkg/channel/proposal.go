package channel

import "github.com/WuKongIM/WuKongIM/pkg/quorumlog"

// ProposalManifestVersion is the original non-expiring exact-append format.
const ProposalManifestVersion = quorumlog.ProposalManifestVersion

// CommandID is the retry-stable identity of one immutable Channel proposal.
type CommandID = quorumlog.CommandID

// EntryDigest is the SHA-256 identity of one durable Channel log entry.
type EntryDigest = quorumlog.EntryDigest

// ProposalManifest binds a Channel proposal to authority and entry identity.
type ProposalManifest = quorumlog.ProposalManifest

// EntryIdentity is the durable identity of one Channel log entry.
type EntryIdentity = quorumlog.EntryIdentity

// AppendOutcome is the closed storage proof for one immutable append attempt.
type AppendOutcome = quorumlog.AppendOutcome

const (
	AppendOutcomeDurable              = quorumlog.AppendOutcomeDurable
	AppendOutcomeAlreadyDurable       = quorumlog.AppendOutcomeAlreadyDurable
	AppendOutcomeDefinitelyNotWritten = quorumlog.AppendOutcomeDefinitelyNotWritten
	AppendOutcomeConflict             = quorumlog.AppendOutcomeConflict
	AppendOutcomeUnknown              = quorumlog.AppendOutcomeUnknown
)

// DeriveProposalEntries constructs the entry hash chain for Channel records.
func DeriveProposalEntries(manifest ProposalManifest, recordCount int, recordAt func(int) Record) ([]EntryIdentity, bool) {
	return quorumlog.DeriveProposalEntries(manifest, recordCount, func(index int) quorumlog.Record {
		record := recordAt(index)
		return quorumlog.Record{
			ID: record.ID, Index: record.Index, Epoch: record.Epoch, Setting: record.Setting,
			FromUID: record.FromUID, ClientMsgNo: record.ClientMsgNo,
			ServerTimestampMS: record.ServerTimestampMS, SyncOnce: record.SyncOnce, Payload: record.Payload, Expire: record.Expire, PublicationMetadata: record.PublicationMetadata,
		}
	})
}

// SealProposalManifest derives and assigns the Channel proposal tail digest.
func SealProposalManifest(manifest ProposalManifest, records []Record) (ProposalManifest, []EntryIdentity, bool) {
	manifest.Digest = EntryDigest{}
	entries, ok := DeriveProposalEntries(manifest, len(records), func(index int) Record { return records[index] })
	if !ok {
		return ProposalManifest{}, nil, false
	}
	manifest.Digest = entries[len(entries)-1].Digest
	return manifest, entries, true
}

// SealProposalManifestTail derives and assigns the Channel proposal tail digest
// and tail EntryIdentity without allocating an intermediate []EntryIdentity slice.
func SealProposalManifestTail(manifest ProposalManifest, records []Record) (ProposalManifest, EntryIdentity, bool) {
	return quorumlog.SealProposalManifestTail(manifest, len(records), func(index int) quorumlog.Record {
		record := records[index]
		return quorumlog.Record{
			ID: record.ID, Index: record.Index, Epoch: record.Epoch, Setting: record.Setting,
			FromUID: record.FromUID, ClientMsgNo: record.ClientMsgNo,
			ServerTimestampMS: record.ServerTimestampMS, SyncOnce: record.SyncOnce, Payload: record.Payload, Expire: record.Expire, PublicationMetadata: record.PublicationMetadata,
		}
	})
}

// VerifyProposalManifest validates manifest and records and verifies the final
// chained entry digest without allocating an intermediate []EntryIdentity slice.
func VerifyProposalManifest(manifest ProposalManifest, records []Record) bool {
	return quorumlog.VerifyProposalManifest(manifest, len(records), func(index int) quorumlog.Record {
		record := records[index]
		return quorumlog.Record{
			ID: record.ID, Index: record.Index, Epoch: record.Epoch, Setting: record.Setting,
			FromUID: record.FromUID, ClientMsgNo: record.ClientMsgNo,
			ServerTimestampMS: record.ServerTimestampMS, SyncOnce: record.SyncOnce, Payload: record.Payload, Expire: record.Expire, PublicationMetadata: record.PublicationMetadata,
		}
	})
}

// ProposalVersionForRecords selects a format only for a new business proposal.
func ProposalVersionForRecords(records []Record) uint16 {
	version := ProposalManifestVersion
	for _, record := range records {
		if len(record.PublicationMetadata) != 0 {
			return quorumlog.PublicationProposalManifestVersion
		}
		if record.Expire != 0 {
			version = quorumlog.ExpirationProposalManifestVersion
		}
	}
	return version
}

// SupportedProposalVersion accepts business formats and explicit MQTT controls.
func SupportedProposalVersion(version uint16) bool {
	return quorumlog.SupportedProposalVersion(version)
}
