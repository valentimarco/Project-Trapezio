// Type surface of the two OpenAPI specs, under the names the app uses.
// `bun run gen:api` regenerates api.d.ts (openapi.yaml) and
// billing.d.ts (openapi.billing.yaml); only this file is hand-written.

export type Api = import('~/types/api').paths
export type Billing = import('~/types/billing').paths

type ApiSchemas = import('~/types/api').components['schemas']
type BillingSchemas = import('~/types/billing').components['schemas']

// ------------------------------------------------------------- openapi.yaml
export type ImportJob = ApiSchemas['Import']
export type ImportListItem = ApiSchemas['ImportListItem']
export type ImportList = ApiSchemas['ImportList']
export type ImportStatus = ApiSchemas['ImportStatus']
export type PlanSheet = ApiSchemas['PlanSheet']
export type SheetPlan = ApiSchemas['SheetPlan']
export type PlanColumn = ApiSchemas['PlanColumn']
export type Target = ApiSchemas['Target']
export type Parser = ApiSchemas['Parser']
export type SheetRole = ApiSchemas['SheetRole']
export type PreviewCell = ApiSchemas['PreviewCell']
export type Match = ApiSchemas['Match']
export type MatchEntity = ApiSchemas['MatchEntity']
export type MatchDecision = ApiSchemas['MatchDecision']
export type MatchSuggestion = ApiSchemas['MatchSuggestion']
export type MatchDecisionInput = ApiSchemas['MatchDecisionInput']
export type Row = ApiSchemas['Row']
export type RowIssue = ApiSchemas['RowIssue']
export type RowStatus = ApiSchemas['RowStatus']
export type Conflict = ApiSchemas['Conflict']
export type ConflictDecisionInput = ApiSchemas['ConflictDecisionInput']
export type ConflictOption = ApiSchemas['ConflictOption']
export type ConflictKind = ApiSchemas['ConflictKind']
export type ConflictEntity = ApiSchemas['ConflictEntity']
export type StageEvent = ApiSchemas['StageEvent']
export type ProgressEvent = ApiSchemas['ProgressEvent']
export type Notification = ApiSchemas['Notification']
export type Candidate = ApiSchemas['Candidate']
export type Placement = ApiSchemas['Placement']

// -------------------------------------------------------- openapi.billing.yaml
// Client, Invoice, InvoiceCharge, ... are the billing variants (names that
// exist in both specs come from billing here, from openapi.yaml above).
export type Client = BillingSchemas['Client']
export type Invoice = BillingSchemas['Invoice']
export type InvoiceCharge = BillingSchemas['InvoiceCharge']
export type MissingItem = BillingSchemas['MissingItem']
export type RuleCheck = BillingSchemas['RuleCheck']
export type Rule = BillingSchemas['Rule']
export type RuleType = BillingSchemas['RuleType']
export type RuleTypeInfo = BillingSchemas['RuleTypeInfo']
export type RuleSet = BillingSchemas['RuleSet']
export type InvoiceTemplate = BillingSchemas['InvoiceTemplate']
export type InvoiceTemplateInput = BillingSchemas['InvoiceTemplateInput']
export type InvoiceCreateInput = BillingSchemas['InvoiceCreateInput']
export type InvoicePlacementsInput = BillingSchemas['InvoicePlacementsInput']
export type TemplateField = BillingSchemas['TemplateField']
export type CatalogField = BillingSchemas['CatalogField']
export type BillingRun = BillingSchemas['BillingRun']
export type Dashboard = BillingSchemas['Dashboard']
export type InvoiceStatus = BillingSchemas['InvoiceStatus']
export type Settings = BillingSchemas['Settings']
export type SettingsInput = BillingSchemas['SettingsInput']
export type Delivery = BillingSchemas['Delivery']
export type RuleSetInput = BillingSchemas['RuleSetInput']
export type ChangedEvent = BillingSchemas['ChangedEvent']
export type InUseDetail = BillingSchemas['InUseDetail']
export type ClientsCreatedPayload = BillingSchemas['ClientsCreatedPayload']
export type PlacementWithNames = BillingSchemas['PlacementWithNames']
export type ConflictWithOwner = Conflict & { owner?: BillingSchemas['ConflictOwner'] }
