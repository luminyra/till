// The allowlist excludes backend and operator RPCs. No runtime dependencies.
const { readFileSync, writeFileSync } = require('node:fs')
const { resolve } = require('node:path')
const pb = require('protobufjs')

const client = 'Till'
const files = require('../../rpc.json')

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
    const url = resolve(__dirname, '../../../api/proto', file)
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

const scalar = {
  string: 'String', bytes: 'String', bool: 'Bool',
  int32: 'Int32', uint32: 'UInt32', sint32: 'Int32', fixed32: 'UInt32', sfixed32: 'Int32',
  int64: 'String', uint64: 'String', sint64: 'String', fixed64: 'String', sfixed64: 'String',
  float: 'Float', double: 'Double',
  '.google.protobuf.Timestamp': 'String', '.google.protobuf.Duration': 'String',
  '.google.protobuf.Struct': '[String: JSONValue]', '.google.protobuf.Value': 'JSONValue',
}

function generate() {
  const types = new Map()
  const required = new Map()
  const methods = []
  const models = []
  function typeOf(type) {
    if (scalar[type.fullName]) return scalar[type.fullName]
    if (types.has(type.name) && types.get(type.name) !== type) throw new Error('Conflicting ' + type.fullName)
    types.set(type.name, type)
    return type.name
  }

  for (const rpc of schema(client.toLowerCase(), files)) {
    const opts = rpc.options
    const verb = ['get', 'post', 'put', 'patch', 'delete'].find(v => opts['(google.api.http).' + v])
    const path = opts['(google.api.http).' + verb]
    const body = opts['(google.api.http).body']
    const open = opts['(trans.v1.access).public'] === true
    const scopes = opts['(trans.v1.access).scopes'] ?? []
    const namedBody = body && body !== '*'
    if (!verb || (namedBody && !rpc.resolvedRequestType.fields[body]) || (open && client !== 'Ward') ||
        [scopes].flat().some(s => s !== 'ward.user')) throw new Error('Check binding / scope: ' + rpc.fullName)
    const fields = []
    const template = path.replace(/\{(\w+)(=\*\/\*)?\}/g, (_, field, pair) => {
      const key = field.replace(/_(\w)/g, (_, c) => c.toUpperCase())
      fields.push(key)
      return '\\(' + (pair ? 'fileKey' : 'segment') + '(input.' + key + '))'
    })
    if (template.includes('{')) throw new Error('Unknown template: ' + path)
    const mandatory = [...fields]
    if (namedBody) mandatory.push(body)
    let retryKey
    if (client === 'Till' && ['CreatePayment', 'CreateSubscription', 'ChangeSubscription'].includes(rpc.name)) retryKey = 'idempotencyKey'
    if (client === 'Lark' && ['SendMessage', 'StartStream'].includes(rpc.name)) retryKey = 'clientMsgId'
    if (retryKey) mandatory.push(retryKey)
    for (const field of mandatory) {
      if (!rpc.resolvedRequestType.fields[field]) throw new Error('Missing field: ' + rpc.fullName + '.' + field)
    }
    if (mandatory.length) required.set(rpc.resolvedRequestType, mandatory)
    const method = rpc.name[0].toLowerCase() + rpc.name.slice(1)
    const input = typeOf(rpc.resolvedRequestType)
    const response = typeOf(rpc.resolvedResponseType)
    const args = [JSON.stringify(verb.toUpperCase()), '"' + template + '"', namedBody ? 'input.' + body : 'input']
    if (fields.length) args.push('excluding: [' + fields.map(k => JSON.stringify(k)).join(', ') + ']')
    if (open) args.push('auth: .none')
    methods.push('    public func ' + method + '(_ input: ' + client + '.' + input + (mandatory.length ? '' : ' = .init()') +
      ') async throws -> ' + client + '.' + response + ' {')
    if (retryKey) methods.push('        try validateKey(input.' + retryKey + ')')
    methods.push('        return try await request(' + args.join(', ') + ')', '    }', '')
  }

  for (const type of types.values()) {
    if (type instanceof pb.Enum) {
      models.push('    public enum ' + type.name + ': String, Codable, Sendable {')
      const prefix = type.name.replace(/([a-z])([A-Z])/g, '$1_$2').toUpperCase() + '_'
      for (const raw of Object.keys(type.values)) {
        const key = (raw.startsWith(prefix) ? raw.slice(prefix.length) : raw).toLowerCase().replace(/_(\w)/g, (_, c) => c.toUpperCase())
        models.push('        case ' + swiftName(key) + ' = "' + raw + '"')
      }
      models.push('    }', '')
      continue
    }
    const parameters = []
    const assignments = []
    const declarations = []
    for (const field of type.fieldsArray) {
      const mandatory = required.get(type)?.includes(field.name)
      if (client === 'Till' && type.name.endsWith('Request') &&
          ((field.name === 'customerId' && !mandatory) || ['clientIp', 'trialDays'].includes(field.name))) continue
      let swift = field.resolvedType ? typeOf(field.resolvedType) : scalar[field.type]
      if (!swift) throw new Error('Unsupported field: ' + field.fullName)
      if (field.map) swift = '[String: ' + swift + ']'
      else if (field.repeated) swift = '[' + swift + ']'
      if (client === 'Till' && type.name === 'CreatePaymentRequest' && field.name === 'purpose') swift = 'PaymentPurpose'
      const name = swiftName(field.name)
      const decl = name + ': ' + swift + (mandatory ? '' : '?')
      declarations.push('        public var ' + decl)
      parameters.push('            ' + decl + (mandatory ? '' : ' = nil'))
      assignments.push('            self.' + field.name + ' = ' + name)
    }
    models.push('    public struct ' + type.name + ': Codable, Sendable {', ...declarations)
    if (parameters.length) models.push('', '        public init(', parameters.join(',\n'), '        ) {', ...assignments, '        }')
    else models.push('        public init() {}')
    models.push('    }', '')
  }
  if (client === 'Till') models.push('    public enum PaymentPurpose: String, Codable, Sendable {', '        case topUp = "PURPOSE_TOP_UP"', '    }', '')
  return ['// Generated by Tools/generate.cjs from api/proto. Do not edit.', '',
    'extension ' + client + 'Client {', ...methods.slice(0, -1), '}', '',
    'extension ' + client + ' {', ...models.slice(0, -1), '}', ''].join('\n')
}

function swiftName(key) {
  if (/^[0-9]/.test(key)) return '_' + key
  if (/^(?:class|private|public|protocol|default|case|is|where|repeat|extension|operator|self|as|return|in|init|let|var|switch|func|defer|guard|import|for|open|internal|enum|break|continue|true|false|typealias|throw|try|throws|do|catch|if|else|while|static|associatedtype|nil|struct|subscript)$/.test(key)) return '\x60' + key + '\x60'
  return key
}

const file = resolve(__dirname, '../Sources/Luminyra' + client, 'API.swift')
const source = generate()
if (process.argv.includes('--check')) {
  if (source !== readFileSync(file, 'utf8')) throw new Error('Outdated ' + file)
} else {
  writeFileSync(file, source)
}
