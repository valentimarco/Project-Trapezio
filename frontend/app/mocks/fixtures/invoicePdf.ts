/**
 * The mock invoice PDF: the exact bytes of the committed
 * `public/mock/invoice.pdf` (both were generated together, so the file
 * `GET /invoices/{id}/pdf` serves is the file a browser download link
 * finds at /mock/invoice.pdf). A minimal valid one-page PDF, ASCII only.
 */
export const fixtureInvoicePdf: string = "%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>\nendobj\n4 0 obj\n<< /Length 349 >>\nstream\nBT /F1 16 Tf 72 780 Td (Gyver Recruiting) Tj ET\nBT /F1 10 Tf 72 758 Td (Mock invoice - served by the billing mock) Tj ET\nBT /F1 12 Tf 72 726 Td (Invoice 2026/0042 - Beta Srl) Tj ET\nBT /F1 10 Tf 72 712 Td (This one-page file stands in for the invoice the backend) Tj ET\nBT /F1 10 Tf 72 698 Td (will render and email when it implements billing.) Tj ET\nendstream\nendobj\n5 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\nxref\n0 6\n0000000000 65535 f \n0000000009 00000 n \n0000000058 00000 n \n0000000115 00000 n \n0000000241 00000 n \n0000000641 00000 n \ntrailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n711\n%%EOF\n"
