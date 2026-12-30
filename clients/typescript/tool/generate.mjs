// Only the reviewed user-facing methods enter the browser SDK. Load the
// original service contracts, without backend-only RPCs or a runtime schema.
import { readFileSync, writeFileSync } from 'node:fs'
import pb from 'protobufjs'

const files = JSON.parse(readFileSync(new URL('../../rpc.json', import.meta.url), 'utf8'))

const scalar = {
  string: 'string', bytes: 'string', bool: 'boolean',
  int32: 'number', uint32: 'number', sint32: 'number', fixed32: 'number', sfixed32: 'number',
  int64: 'string', uint64: 'string', sint64: 'string', fixed64: 'string', sfixed64: 'string',
  float: 'number', double: 'number',
  '.google.protobuf.Timestamp': 'string', '.google.protobuf.Duration': 'string',
  '.google.protobuf.Struct': 'Record<string, unknown>', '.google.protobuf.Value': 'unknown',
  '.google.protobuf.Empty': 'Record<string, never>',
}

function schema(name, files) {
  const root = new pb.Root()
  const seen = new Map()
  function load(file) {
    if (seen.has(file)) return seen.get(file)
    if (pb.common[file]) {
      root.addJSON(pb.common[file].nested)
      seen.set(file, null)
      return
    }
    if (!file.startsWith(name + '/')) return
    const url = new URL('../../../api/proto/' + file, import.meta.url)
    const parsed = pb.parse(readFileSync(url, 'utf8'), root)
    seen.set(file, parsed.package)
    for (const dependency of parsed.imports ?? []) load(dependency)
    return parsed.package
  }
  const selected = []
  for (const [file, services] of Object.entries(files)) {
    const pkg = load(name + '/' + file + '.proto')
    for (const [service, methods] of Object.entries(services)) {
      const api = root.lookupService(pkg + '.' + service)
      for (const method of methods.split(' ')) {
        const rpc = api.methods[method]
        if (!rpc) throw new Error('Missing RPC: ' + service + '.' + method)
        selected.push(rpc)
      }
    }
  }
  root.resolveAll()
  return selected
}

function generate(client, files) {
  const selected = schema(client.toLowerCase(), files)
  const types = new Map()
  const required = new Map()
  function typeOf(type, prefix = '') {
    if (scalar[type.fullName]) return scalar[type.fullName]
    if (types.has(type.name) && types.get(type.name) !== type) throw new Error('Conflicting ' + type.fullName)
    types.set(type.name, type)
    return prefix + type.name
  }

  const output = ['export class ' + client + 'Client {', '  readonly #http: Http']
  output.push('', '  constructor(options: HttpOptions) {',
    '    this.#http = new Http(options)')
  output.push('  }')

  for (const rpc of selected) {
    const opts = rpc.options
    const verb = ['get', 'post', 'put', 'patch', 'delete'].find(v => opts['(google.api.http).' + v])
    const path = opts['(google.api.http).' + verb]
    const body = opts['(google.api.http).body']
    const open = opts['(trans.v1.access).public'] === true
    const scopes = opts['(trans.v1.access).scopes'] ?? []
    const namedBody = body && body !== '*'
    if (!verb || (namedBody && !rpc.resolvedRequestType.fields[body]) || open || [scopes].flat().some(s => s !== 'ward.user')) {
      throw new Error('Review binding or scope: ' + rpc.fullName)
    }
    const fields = []
    const template = path.replace(/\{(\w+)\}/g, (_, field) => {
      const key = field.replace(/_(\w)/g, (_, c) => c.toUpperCase())
      if (!rpc.resolvedRequestType.fields[key]) throw new Error('Invalid path: ' + path)
      fields.push(key)
      return '${segment(' + key + ')}'
    })
    if (template.replace(/\$\{[^}]+\}/g, '').includes('{')) throw new Error('Unsupported binding: ' + path)
    const requiredFields = [...fields]
    if (namedBody) requiredFields.push(body)
    // These retry keys are mandatory even though proto3 declares scalar fields.
    if (['CreatePayment', 'CreateSubscription', 'ChangeSubscription'].includes(rpc.name)) requiredFields.push('idempotencyKey')
    for (const field of requiredFields) {
      if (!rpc.resolvedRequestType.fields[field]) throw new Error('Missing field: ' + rpc.fullName + '.' + field)
    }
    if (requiredFields.length) required.set(rpc.resolvedRequestType, requiredFields)
    const method = rpc.name[0].toLowerCase() + rpc.name.slice(1)
    const input = typeOf(rpc.resolvedRequestType, client + '.')
    const response = typeOf(rpc.resolvedResponseType, client + '.')
    output.push('', '  ' + method + '(input: ' + input + (requiredFields.length ? '' : ' = {}') + ', signal?: AbortSignal): Promise<' + response + '> {')
    if (requiredFields.includes('idempotencyKey')) {
      output.push('    checkIdempotencyKey(input.idempotencyKey)')
    }
    if (rpc.name === 'CreatePayment') {
      output.push("    if (input.purpose !== undefined && input.purpose !== 'PURPOSE_TOP_UP') throw new TypeError('Expected a top-up')")
    }
    if (fields.length) output.push('    const { ' + fields.join(', ') + ', ...rest } = input')
    const data = namedBody ? 'input.' + body : fields.length ? 'rest' : 'input'
    output.push("    return this.#http.request('" + verb.toUpperCase() + "', `" + template + "`, " + data + ", { signal })", '  }')
  }
  output.push('}', '', 'export namespace ' + client + ' {')
  for (const type of types.values()) {
    if (type instanceof pb.Enum) {
      output.push('  export type ' + type.name + ' = ' + Object.keys(type.values).map(v => "'" + v + "'").join(' | '), '')
      continue
    }
    const fields = []
    for (const field of type.fieldsArray) {
      if (type.name.endsWith('Request')) {
        if (field.name === 'customerId' && !required.get(type)?.includes(field.name)) continue
        if (field.name === 'clientIp' || field.name === 'trialDays') continue
      }
      let ts = field.resolvedType ? typeOf(field.resolvedType) : scalar[field.type]
      if (!ts) throw new Error('Unsupported field: ' + field.fullName)
      if (field.map) ts = 'Record<string, ' + ts + '>'
      else if (field.repeated) ts += '[]'
      if (type.name === 'CreatePaymentRequest' && field.name === 'purpose') ts = "'PURPOSE_TOP_UP'"
      const optional = required.get(type)?.includes(field.name) ? '' : '?'
      fields.push('    ' + field.name + optional + ': ' + ts)
    }
    if (fields.length) output.push('  export interface ' + type.name + ' {', ...fields, '  }', '')
    else output.push('  export type ' + type.name + ' = Record<string, never>', '')
  }
  output.pop()
  output.push('}', '')
  return output.join('\n')
}

const header = `// Generated by tool/generate.mjs from the service contracts. Do not edit.
import { Http, segment, type HttpOptions } from './http.js'
import { checkIdempotencyKey } from './validate.js'
`
const source = header + '\n' + generate('Till', files)
const file = new URL('../src/till.ts', import.meta.url)
if (process.argv.includes('--check')) {
  if (source !== readFileSync(file, 'utf8')) throw new Error('Stale till.ts. Run npm run generate')
} else {
  writeFileSync(file, source)
}
