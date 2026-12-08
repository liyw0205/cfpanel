export type D1Table = { name: string; type: 'table' | 'view'; sql: string }
export type D1TablesPage = { items: D1Table[]; offset: number; hasMore: boolean }
export type D1RowsPage = { table: D1Table; columns: string[]; rows: string[][]; offset: number; hasMore: boolean }
export type D1ExportOptions = { table: string; mode: 'full' | 'schema' | 'data' }
export type D1ExportRecord = { entryId: string; revision: number; options: D1ExportOptions; startedAt: string; bookmark: string; status: 'starting' | 'active' | 'complete' | 'error' }

export function d1Cell(raw: string) {
  if (raw === 'null') return 'NULL'
  // Parse strings only. Numbers stay in their original API representation.
  if (raw.startsWith('"')) { try { return JSON.parse(raw) as string } catch { return raw } }
  return raw
}
