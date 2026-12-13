package main

import "gyver/internal/pipeline/plan"

// vocab holds 10 header variants per target, indexed by sheet number, so the
// same field is named differently on every sheet of a workbook.
var vocab = map[plan.Target][10]string{
	plan.PlacementRAL:         {"RAL", "Retribuzione annua lorda", "Stipendio", "Guadagno", "Salary", "Compenso annuo", "Lordo annuo", "R.A.L.", "Annual gross", "Retrib. lorda €"},
	plan.ClientName:           {"Azienda", "Cliente", "Società", "Ragione sociale", "Company", "Client", "Customer", "Impresa", "Ditta", "Nome cliente"},
	plan.CandidateFullName:    {"Candidato", "Nominativo", "Ingegnere", "Risorsa", "Consulente", "Engineer", "Nome e cognome", "Persona", "Dipendente", "Full name"},
	plan.AccountManagerName:   {"Account", "Account manager", "Referente", "Commerciale", "Gestore", "AM", "Sales", "Responsabile", "Owner", "Seguito da"},
	plan.PlacementSignedAt:    {"Mese firma", "Data firma", "Firmato il", "Signed", "Data contratto", "Sottoscrizione", "Mese chiusura", "Signing date", "Data accordo", "Closing"},
	plan.PlacementStartDate:   {"Mese inizio", "Data inizio", "Start", "Inizio attività", "Decorrenza", "Primo giorno", "Ingresso", "Start date", "Avvio", "Data ingresso"},
	plan.PlacementEndDate:     {"Mese fine", "Data fine", "End", "Fine contratto", "Scadenza", "Ultimo giorno", "Uscita", "End date", "Termine", "Data uscita"},
	plan.PlacementFeePercent:  {"%", "Percentuale", "Fee %", "Provvigione", "Commissione %", "Perc.", "Success fee %", "Aliquota", "Tasso", "Quota %"},
	plan.PlacementFeeAmount:   {"Importo", "Fee", "Compenso", "Ammontare", "Amount", "Totale fee", "Valore", "Da fatturare", "Corrispettivo", "Imponibile"},
	plan.PlacementFeeInvoiced: {"Fatturato", "Fattura emessa", "Invoiced", "Emessa", "Fatt.", "Billed", "Stato fattura", "Fatturata?", "Già fatturato", "Invoice sent"},

	plan.CandidateRole:        {"Ruolo", "Mansione", "Role", "Posizione", "Profilo", "Job title", "Qualifica", "Figura", "Inquadramento", "Seniority"},
	plan.CandidateNationality: {"Nazionalità", "Cittadinanza", "Nationality", "Paese", "Nazione", "Country", "Origine", "Provenienza", "Naz.", "Citizenship"},
	plan.CandidateBirthDate:   {"Data di nascita", "Nato il", "Birth date", "Nascita", "DOB", "Data nascita", "Born", "Anno di nascita", "Nato/a il", "Birthday"},
	plan.AccountManagerEmail:  {"Email account", "Mail referente", "AM email", "Email commerciale", "E-mail gestore", "Contatto AM", "Sales email", "Email responsabile", "Owner email", "Mail AM"},
	plan.InvoiceNumber:        {"N. fattura", "Numero fattura", "Invoice no.", "Fattura n.", "Rif. fattura", "Nr. fatt.", "Invoice number", "Protocollo fattura", "Num. fattura", "Fattura"},
	plan.InvoiceIssuedAt:      {"Data fattura", "Emessa il", "Invoice date", "Data emissione", "Fatturata il", "Data fatt.", "Issued", "Emissione", "Data invoice", "Fattura del"},

	plan.SubscriptionAmount:    {"Canone", "Importo canone", "Abbonamento", "Fee mensile", "Monthly fee", "Canone mensile", "Quota", "Subscription", "Costo", "Rata"},
	plan.SubscriptionRenewDay:  {"Giorno rinnovo", "Rinnovo (giorno)", "Renewal day", "Giorno addebito", "Scadenza mensile", "Giorno del mese", "Billing day", "Gg rinnovo", "Rinnova il", "Day of month"},
	plan.SubscriptionStartedAt: {"Attivo dal", "Data attivazione", "Started", "Inizio abbonamento", "Dal", "Activation", "Sottoscritto il", "Start", "Partenza", "Attivazione"},
	plan.SubscriptionCancelled: {"Cancellato il", "Disdetta", "Cancelled", "Data disdetta", "Termine abbonamento", "Chiuso il", "Ended", "Recesso", "Fine abbonamento", "Disattivato il"},

	plan.ClientFeePercentage:  {"Fee standard %", "Percentuale concordata", "Default fee %", "Provvigione standard", "% accordo", "Fee base", "Contract fee %", "Aliquota cliente", "Tasso base", "Fee %"},
	plan.ClientCourtesyEmails: {"Email cortesia", "Mail amministrazione", "Courtesy emails", "Indirizzi cortesia", "Contatti fatturazione", "Email copia", "CC", "Destinatari fattura", "Mail contabilità", "Email di cortesia"},
	plan.ClientRequiresPO:     {"PO obbligatorio", "Richiede ordine", "PO required", "Serve PO", "Ordine di acquisto", "Needs PO", "Richiesta PO", "PO?", "Con ordine", "Obbligo PO"},
}

// Pair variants for sheets that split the full name in two columns; indices 7-9
// are the ones the brief names, the rest are fillers.
var (
	pairFirst = [10]string{"Nome", "Nome", "Nome", "Nome", "Nome", "Nome", "Nome", "Nome", "First name", "Name"}
	pairLast  = [10]string{"Cognome", "Cognome", "Cognome", "Cognome", "Cognome", "Cognome", "Cognome", "Cognome", "Last name", "Surname"}
)

// extraHeaders map to the "extra" target. The first five are the brief's.
var extraHeaders = []string{
	"Note", "Sede", "Telefono", "PO", "Commenti",
	"Settore", "Referente HR", "Città", "CAP", "Codice progetto", "Priorità", "Canale",
	"Stato", "Tag", "Livello", "Reparto", "Contratto", "CCNL", "Benefit", "Auto aziendale",
	"Smart working", "Lingua", "Fonte", "Budget",
}

var itMonths = [12]string{"Gennaio", "Febbraio", "Marzo", "Aprile", "Maggio", "Giugno", "Luglio", "Agosto", "Settembre", "Ottobre", "Novembre", "Dicembre"}

var firstNames = []string{
	"Mario", "Luca", "Marco", "Giuseppe", "Andrea", "Francesco", "Alessandro", "Matteo", "Lorenzo", "Davide",
	"Simone", "Federico", "Riccardo", "Stefano", "Paolo", "Giovanni", "Antonio", "Roberto", "Fabio", "Daniele",
	"Anna", "Giulia", "Francesca", "Chiara", "Sara", "Elena", "Martina", "Valentina", "Alessia", "Federica",
	"Silvia", "Laura", "Paola", "Elisa", "Ilaria", "Claudia", "Roberta", "Cristina", "Serena", "Giorgia",
	"Gianluca", "Michele", "Emanuele", "Nicola", "Pietro", "Tommaso", "Filippo", "Enrico", "Massimo", "Vincenzo",
	"Beatrice", "Camilla", "Veronica", "Monica", "Barbara", "Elisabetta", "Eleonora", "Marta", "Irene", "Michela",
	"Gianfranco", "Ludovica", "Raffaele", "Domenico", "Salvatore", "Teresa", "Rosa", "Carla", "Lucia", "Alberto",
}

var lastNames = []string{
	"Rossi", "Russo", "Ferrari", "Esposito", "Bianchi", "Romano", "Colombo", "Ricci", "Marino", "Greco",
	"Bruno", "Gallo", "Conti", "De Luca", "Mancini", "Costa", "Giordano", "Rizzo", "Lombardi", "Moretti",
	"Barbieri", "Fontana", "Santoro", "Mariani", "Rinaldi", "Caruso", "Ferrara", "Galli", "Martini", "Leone",
	"Longo", "Gentile", "Martinelli", "Vitale", "Lombardo", "Serra", "Coppola", "De Santis", "D'Angelo", "Marchetti",
	"Parisi", "Villa", "Conte", "Ferretti", "Sala", "De Angelis", "Di Stefano", "Del Vecchio", "La Rosa", "Dal Pozzo",
	"Monti", "Cattaneo", "Morelli", "Amato", "Silvestri", "Mazza", "Testa", "Grassi", "Pellegrini", "Palumbo",
	"Bernardi", "Valentini", "Guidi", "Bellini", "Benedetti", "Orlando", "Piras", "Messina", "Sanna", "Neri",
	"Da Ros", "Di Marco", "De Rosa", "Del Gaudio", "Lo Presti", "Fabbri", "Basile", "Farina", "Ruggiero", "Carbone",
}

var companyBases = []string{
	"Rossi", "Bianchi", "Ferrari", "Colombo", "Ricci", "Marino", "Greco", "Bruno", "Gallo", "Conti",
	"Mancini", "Costa", "Giordano", "Lombardi", "Moretti", "Barbieri", "Fontana", "Santoro", "Mariani", "Rinaldi",
	"Acme", "Alfa", "Beta", "Delta", "Omega", "Vega", "Orion", "Sirio", "Atlas", "Nova",
	"Adriatica", "Tirrena", "Padana", "Alpina", "Ligure", "Etrusca", "Sabauda", "Lagunare", "Appennino", "Dolomiti",
}

var companySectors = []string{
	"Meccanica", "Impianti", "Software", "Logistica", "Automazione", "Energia", "Costruzioni", "Elettronica",
	"Telecomunicazioni", "Ingegneria", "Servizi", "Tecnologie", "Sistemi", "Industriale", "Robotica",
}

var companySuffixes = []string{"S.p.A.", "S.r.l.", "S.n.c.", "S.r.l.s."}

var nationalities = []string{"Italiana", "Italiana", "Italiana", "Romena", "Albanese", "Spagnola", "Francese", "Tedesca", "Brasiliana", "Indiana"}

var roles = []string{
	"Ingegnere meccanico", "Sviluppatore backend", "Project manager", "Ingegnere elettronico", "Data analyst",
	"Responsabile qualità", "Ingegnere gestionale", "DevOps engineer", "Tecnico di processo", "Progettista CAD",
}

var noteTexts = []string{"Da richiamare", "Ok", "In attesa di conferma", "Contratto inviato", "Prova superata", "Referenze verificate", "Nessuna nota"}

var noteSheetLines = []string{
	"Note di consegna del file",
	"I dati di questo workbook sono stati esportati a mano dal gestionale.",
	"I fogli precedenti contengono le chiusure suddivise per periodo.",
	"Attenzione: alcuni importi sono stati inseriti come testo.",
	"Per dubbi sui nominativi contattare l'ufficio amministrativo.",
	"Le fatture di dicembre non sono ancora state riconciliate.",
	"",
	"Ultimo aggiornamento: fine mese.",
}

var sheetNamesPlacement = [10]string{
	"Closing Q1", "Placement Q2", "Contratti firmati", "CV chiusi", "Ingegneri 2025",
	"Archivio", "Placement 2024", "Abbonamenti", "Anagrafica clienti", "Placement 2023",
}
