// Generates the client from neo's public OpenAPI document (the operations a credential may call):
//
//   src/client/generated/neo.ts           the types of every path, operation and schema (openapi-typescript)
//   src/client/generated/operations.ts    one typed method per operation, grouped as neo.<group>.<method>()
//
//   bun run generate                  reads the repository's snapshot, spec/openapi.json
//   bun run generate <path-or-url>    reads another file (neo's gen/openapi/neo.public.swagger.json) or a URL
//
// neo publishes Swagger 2.0 (protoc-gen-openapiv2) and openapi-typescript reads OpenAPI 3, so a 2.0 document is
// converted with swagger2openapi first; an OpenAPI 3 document is used as it is.
//
// Methods are named from the operationId, never by hand: its first word is the method (ListDomains -> list) and the
// rest the group (domains). A group is plural when a List operation names the plural (GetDomain -> domains.get,
// since ListDomains exists), else it keeps the operation's noun (GetUsage -> usage.get). The {orgId} of a path is
// the credential's organization, which the client fills from GET /v1/access/current, so no method takes it; the
// other path parameters are the method's leading arguments, in path order.
import { readFile, writeFile } from "node:fs/promises";
import { basename, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import openapiTS, { astToString, type OpenAPI3 } from "openapi-typescript";
import swagger2openapi from "swagger2openapi";

const SNAPSHOT = new URL("../../../spec/openapi.json", import.meta.url);
const TYPES = new URL("../src/client/generated/neo.ts", import.meta.url);
const METHODS = new URL("../src/client/generated/operations.ts", import.meta.url);

/** Operations the client implements itself rather than as a generated method. */
const OWN: Record<string, string> = {
  GetCurrentAccess: "neo.access.current(), which keeps the answer the organization is filled from",
};

/** Names of the client that no group may take. */
const RESERVED = new Set(["access", "mcp", "raw", "signOut", "call"]);

const METHODS_OF_PATH = ["get", "put", "post", "delete", "patch"] as const;

type Doc = { swagger?: string; openapi?: string; info?: { title?: string; version?: string } };

interface OperationObject {
  operationId?: string;
  summary?: string;
  parameters?: Array<{ name?: string; in?: string; schema?: { type?: string }; $ref?: string }>;
  security?: Array<Record<string, string[]>>;
}

/** Reads the document; label names it in the generated header without the local path. */
async function load(source: string): Promise<{ doc: Doc; label: string }> {
  if (/^https?:\/\//i.test(source)) {
    const res = await fetch(source, { headers: { accept: "application/json" } });
    if (!res.ok) {
      throw new Error(`${source}: HTTP ${res.status}`);
    }
    return { doc: (await res.json()) as Doc, label: source };
  }
  const path = resolve(process.cwd(), source);
  return { doc: JSON.parse(await readFile(path, "utf8")) as Doc, label: basename(path) };
}

async function toOpenAPI3(doc: Doc): Promise<OpenAPI3> {
  if (doc.swagger === "2.0") {
    const converted = await swagger2openapi.convertObj(doc as Parameters<typeof swagger2openapi.convertObj>[0], {
      patch: true,
      warnOnly: true,
    });
    return converted.openapi as unknown as OpenAPI3;
  }
  if (typeof doc.openapi === "string" && doc.openapi.startsWith("3.")) {
    return doc as unknown as OpenAPI3;
  }
  throw new Error("the document is neither Swagger 2.0 nor OpenAPI 3");
}

interface Method {
  operationId: string;
  group: string;
  name: string;
  httpMethod: string;
  path: string;
  summary: string;
  scopes: string[];
  /** The path parameters a caller passes, in path order ({orgId} is filled by the client). */
  args: string[];
}

function lowerFirst(s: string): string {
  return s.charAt(0).toLowerCase() + s.slice(1);
}

/** The methods of every operation, by the naming rule at the top of this file. */
function methodsOf(api: OpenAPI3): Method[] {
  const found: Array<Omit<Method, "group" | "name"> & { verb: string; noun: string }> = [];
  for (const [path, item] of Object.entries(api.paths ?? {})) {
    for (const httpMethod of METHODS_OF_PATH) {
      const op = (item as Record<string, OperationObject | undefined>)[httpMethod];
      if (op === undefined) {
        continue;
      }
      const id = op.operationId;
      if (!id) {
        throw new Error(`${httpMethod.toUpperCase()} ${path} has no operationId`);
      }
      if (id in OWN) {
        continue;
      }
      const words = id.match(/[A-Z][a-z0-9]*/g) ?? [];
      if (words.length < 2 || words.join("") !== id) {
        throw new Error(`operationId ${id} is not a verb followed by a noun`);
      }
      const params = [...path.matchAll(/\{([^}]+)\}/g)].map((m) => m[1] ?? "");
      for (const param of op.parameters ?? []) {
        if (param.in === "path" && param.schema?.type !== "string") {
          throw new Error(`${id}: path parameter ${param.name} is not a string`);
        }
      }
      found.push({
        operationId: id,
        verb: lowerFirst(words[0] ?? ""),
        noun: words.slice(1).join(""),
        httpMethod,
        path,
        summary: (op.summary ?? "").trim(),
        scopes: (op.security ?? []).flatMap((s) => s.oauth2 ?? []),
        args: params.filter((p) => p !== "orgId"),
      });
    }
  }
  const plurals = new Set(found.filter((m) => m.verb === "list").map((m) => m.noun));
  const seen = new Map<string, string>();
  const methods = found.map(({ verb, noun, ...m }) => {
    const group = lowerFirst(verb === "list" || !plurals.has(`${noun}s`) ? noun : `${noun}s`);
    const key = `${group}.${verb}`;
    if (RESERVED.has(group)) {
      throw new Error(`${m.operationId} would become neo.${key}, but neo.${group} is the client's own`);
    }
    const other = seen.get(key);
    if (other !== undefined) {
      throw new Error(`${m.operationId} and ${other} would both become neo.${key}`);
    }
    seen.set(key, m.operationId);
    return { ...m, group, name: verb };
  });
  return methods.sort((a, b) => a.group.localeCompare(b.group) || a.name.localeCompare(b.name));
}

/** The source of operations.ts. */
function render(methods: Method[], header: string): string {
  const groups = new Map<string, Method[]>();
  for (const m of methods) {
    groups.set(m.group, [...(groups.get(m.group) ?? []), m]);
  }
  const out = [
    header,
    'import type { HttpMethod, MethodArgs, MethodOptions, SuccessBody } from "../types.js";',
    'import type { operations } from "./neo.js";',
    "",
    "/**",
    " * neo's REST operations, one method each, grouped by the resource their operationId names. The {orgId} of a path",
    " * is the credential's organization, which the client fills in, so no method takes it.",
    " */",
    "export abstract class Operations {",
    "  protected abstract call<O>(",
    "    method: HttpMethod,",
    "    template: string,",
    "    path: Readonly<Record<string, string>>,",
    "    options: MethodOptions<O> | undefined,",
    "  ): Promise<SuccessBody<O>>;",
  ];
  for (const [group, list] of groups) {
    out.push("", `  readonly ${group} = {`);
    for (const m of list) {
      const op = `operations["${m.operationId}"]`;
      const scope = m.scopes.length > 0 ? `, scope \`${m.scopes.join("` or `")}\`` : "";
      const params = [...m.args.map((a) => `${a}: string`), `...[options]: MethodArgs<${op}>`].join(", ");
      const path = m.args.length > 0 ? `{ ${m.args.join(", ")} }` : "{}";
      out.push(
        "    /**",
        `     * ${m.summary || m.operationId}`,
        "     *",
        `     * \`${m.httpMethod.toUpperCase()} ${m.path}\` (${m.operationId}${scope}).`,
        "     */",
        `    ${m.name}: (${params}) =>`,
        `      this.call<${op}>("${m.httpMethod}", "${m.path}", ${path}, options),`,
      );
    }
    out.push("  };");
  }
  out.push("}", "");
  return out.join("\n");
}

const source = process.argv[2] ?? fileURLToPath(SNAPSHOT);
const { doc, label } = await load(source);
const api = await toOpenAPI3(doc);
const title = [doc.info?.title, doc.info?.version].filter(Boolean).join(" ");
const header =
  `// Generated by scripts/generate.ts from ${title || "neo's OpenAPI document"} (${label}). Do not edit.\n` +
  "// Regenerate with: bun run generate [path-or-url]\n";
const methods = methodsOf(api);
await writeFile(TYPES, `${header}\n${astToString(await openapiTS(api))}`);
await writeFile(METHODS, render(methods, header));
console.log(`wrote src/client/generated/neo.ts and operations.ts (${methods.length} methods) from ${label}`);
