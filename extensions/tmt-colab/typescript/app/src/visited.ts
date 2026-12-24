// Disposable #9143 measurement. Only geometric values survive leaving a page.
type Visit = { frameHeight?: number; heights: Map<string, number> };
const visits = new Map<string, Visit>();
export function visit(id: string) {
  let record = visits.get(id);
  if (!record) {
    record = { heights: new Map() };
    if (visits.size >= 16) visits.delete(visits.keys().next().value!);
    visits.set(id,record);
  }
  return record;
}
