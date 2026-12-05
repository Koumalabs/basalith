import type { BaseHealth, StatusRange } from "../../api-types";
import { useBaseRead, type BaseRead } from "./useBaseRead";

// Health of a database over the period: one polled read (60 s), tab visible.
// Error classification: see useBaseRead.
export function useHealth(name: string, range: StatusRange, enabled: boolean): BaseRead<BaseHealth> {
  const db = encodeURIComponent(name);
  return useBaseRead((get) => get<BaseHealth>(`/api/v1/status/bases/${db}?range=${range}`), `${name}|${range}`, enabled);
}
