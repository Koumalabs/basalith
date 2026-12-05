import { formatInt } from "../../format";
// Integer in English, thousands separated: "1,000".
export const num = (n: number): string => formatInt(n);
// "1 connection", "2 connections": English plural, the number separated.
export const connections = (n: number): string => `${num(n)} ${n === 1 ? "connection" : "connections"}`;
