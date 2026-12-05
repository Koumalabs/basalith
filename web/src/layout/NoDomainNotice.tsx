import { Link } from "react-router";
import type { CertMode } from "../api-types";
import { buttonClass, Callout } from "../ui";

// Quiet notice while the server has no domain and serves a self-signed
// certificate. Nothing in any other mode.
export default function NoDomainNotice({ certMode, className }: { certMode: CertMode | undefined; className?: string }) {
  if (certMode !== "selfsigned") return null;
  return (
    <Callout tone="info" role="note" className={className}>
      Connections are encrypted, but your applications cannot verify this server.{" "}
      <Link to="/server/domain" className={buttonClass({ variant: "link", className: "font-medium text-t1" })}>Add a domain</Link>
      {" "}to fix it.
    </Callout>
  );
}
