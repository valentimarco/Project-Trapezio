// Package plan holds the import-plan vocabulary: the fixed field catalog the
// LLM classifies spreadsheet columns onto, plus parsers and sheet roles.
package plan

import "gyver/internal/pipeline/parse"

// Target is one entry of the field catalog.
type Target string

const (
	ClientName            Target = "client.name"
	ClientFeePercentage   Target = "client.fee_percentage"
	ClientCourtesyEmails  Target = "client.courtesy_emails"
	ClientRequiresPO      Target = "client.requires_po"
	CandidateFullName     Target = "candidate.full_name"
	CandidateFirstName    Target = "candidate.first_name"
	CandidateLastName     Target = "candidate.last_name"
	CandidateBirthDate    Target = "candidate.birth_date"
	CandidateNationality  Target = "candidate.nationality"
	CandidateMainRole     Target = "candidate.main_role"
	AccountManagerName    Target = "account_manager.name"
	AccountManagerEmail   Target = "account_manager.email"
	PlacementSignedAt     Target = "placement.signed_at"
	PlacementStartDate    Target = "placement.start_date"
	PlacementEndDate      Target = "placement.end_date"
	PlacementRAL          Target = "placement.ral"
	PlacementFeePercent   Target = "placement.fee_percentage"
	PlacementFeeAmount    Target = "placement.fee_amount"
	PlacementFeeInvoiced  Target = "placement.fee_invoiced"
	InvoiceNumber         Target = "invoice.number"
	InvoiceIssuedAt       Target = "invoice.issued_at"
	SubscriptionAmount    Target = "subscription.amount"
	SubscriptionRenewDay  Target = "subscription.renewal_day"
	SubscriptionStartedAt Target = "subscription.started_at"
	SubscriptionCancelled Target = "subscription.cancelled_at"
	Extra                 Target = "extra"
	Ignore                Target = "ignore"
)

// AllTargets returns the whole catalog in its canonical order.
func AllTargets() []Target {
	return []Target{
		ClientName, ClientFeePercentage, ClientCourtesyEmails, ClientRequiresPO,
		CandidateFullName, CandidateFirstName, CandidateLastName, CandidateBirthDate, CandidateNationality, CandidateMainRole,
		AccountManagerName, AccountManagerEmail,
		PlacementSignedAt, PlacementStartDate, PlacementEndDate, PlacementRAL, PlacementFeePercent, PlacementFeeAmount, PlacementFeeInvoiced,
		InvoiceNumber, InvoiceIssuedAt,
		SubscriptionAmount, SubscriptionRenewDay, SubscriptionStartedAt, SubscriptionCancelled,
		Extra, Ignore,
	}
}

// Parser names how a column's raw cell values are turned into typed values.
// The vocabulary is owned by the parse package, next to the parsers that
// implement it, and re-exported here so plan and parse cannot drift apart.
type Parser = parse.Parser

const (
	ParserText      = parse.ParserText
	ParserInt       = parse.ParserInt
	ParserMoney     = parse.ParserMoney
	ParserPercent   = parse.ParserPercent
	ParserDate      = parse.ParserDate
	ParserBool      = parse.ParserBool
	ParserEmailList = parse.ParserEmailList
	ParserFullName  = parse.ParserFullName
)

// SheetRole says what the importer does with a sheet.
type SheetRole string

const (
	RoleRecords      SheetRole = "records"
	RoleContinuation SheetRole = "continuation"
	RoleSkip         SheetRole = "skip"
)
