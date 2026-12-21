// 从同一份 OpenAPI 同时生成类型和运行时守卫。预编译校验器，页面无需动态执行代码。
import { readFileSync, writeFileSync } from 'node:fs'
import { parse } from 'yaml'
import { buildSync } from 'esbuild'
import openapiTS, { astToString } from 'openapi-typescript'
import Ajv from 'ajv/dist/2020.js'
import standalone from 'ajv/dist/standalone/index.js'
import formats from 'ajv-formats'

for (const [version, name, includes] of [
  [
    'v1',
    'readyrec',
    ['Error', 'Dataset', 'DatasetSpec', 'Strategy', 'Scenes', 'Build', 'Live', 'Import', 'Delivery'],
  ],
  [
    'v2',
    'batch',
    ['Dataset', 'Model', 'Build', 'Workspace', 'Plan', 'Prepare', 'List', 'Course', 'Live', 'HivePreview'],
  ],
]) {
  const spec = parse(readFileSync('../docs/reference/api/' + name + '.openapi.yaml', 'utf8'), {
    uniqueKeys: true,
  })
  if (version === 'v2') {
    const course = JSON.parse(readFileSync('../docs/reference/api/course-task.schema.json', 'utf8'))
    course.properties.model_plan = { $ref: '#/components/schemas/Plan' }
    spec.components.schemas.Course = course
  }
  const ast = await openapiTS(spec, { emptyObjectsUnknown: true, defaultNonNullable: false })
  writeFileSync('src/api/' + version + '.ts', astToString(ast))
  const validator = new Ajv({ strict: false, inlineRefs: false, code: { source: true, esm: true } })
  formats(validator)
  const schemas = Object.fromEntries(includes.map((key) => [key, 'api#/components/schemas/' + key]))
  let types = 'import type {components, operations} from "./' + version + '"\n'
  for (const key of includes)
    types += 'export function ' + key + '(value:unknown):value is components["schemas"]["' + key + '"]\n'
  if (version === 'v1') {
    for (const [path, methods] of Object.entries(spec.paths)) {
      for (const [method, op] of Object.entries(methods)) {
        if (
          !['getWorkspace', 'listModels', 'listSources', 'listSinks', 'previewBuild'].includes(op.operationId)
        )
          continue
        schemas[op.operationId] =
          'api#/paths/' +
          path.replaceAll('/', '~1') +
          '/' +
          method +
          '/responses/200/content/application~1json/schema'
        types +=
          'export function ' +
          op.operationId +
          '(value:unknown):value is operations["' +
          op.operationId +
          '"]["responses"][200]["content"]["application/json"]\n'
      }
    }
  }
  validator.addSchema(spec, 'api')
  const code = standalone(validator, schemas)
  const result = buildSync({
    stdin: { contents: code, resolveDir: process.cwd() },
    write: false,
    bundle: true,
    format: 'esm',
  })
  writeFileSync('src/api/check-' + version + '.js', result.outputFiles[0].text)
  writeFileSync('src/api/check-' + version + '.d.ts', types)
}

// Studio contracts are versioned independently of the legacy console.
for (const [name, folder, guards] of [
  ['openapi', ''],
  ['data.openapi', 'data/'],
  ['spark.openapi', 'spark/'],
  ['trainer', 'trainer/', ['Run', 'RunPage', 'Replay', 'OutcomeEvaluation']],
  ['delivery', 'delivery/', ['Release', 'Releases']],
]) {
  const schema = new URL('../docs/studio/contracts/' + name + '.yaml', import.meta.url)
  const spec = parse(readFileSync(schema, 'utf8'))
  const ast = await openapiTS(spec)
  writeFileSync('src/studio/' + folder + 'contracts.d.ts', astToString(ast))
  if (!guards) continue
  const validator = new Ajv({ strict: false, inlineRefs: false, code: { source: true, esm: true } })
  formats(validator)
  validator.addSchema(spec, 'studio')
  const keys = Object.fromEntries(guards.map((key) => [key, 'studio#/components/schemas/' + key]))
  const result = buildSync({
    stdin: { contents: standalone(validator, keys), resolveDir: process.cwd() },
    write: false,
    bundle: true,
    format: 'esm',
  })
  const types = guards.map(
    (key) => `export function ${key}(value:unknown): value is components["schemas"]["${key}"]`,
  )
  writeFileSync('src/api/check-' + name + '.js', result.outputFiles[0].text)
  writeFileSync(
    'src/api/check-' + name + '.d.ts',
    `import type {components} from '../studio/${folder}contracts'\n${types.join('\n')}\n`,
  )
}
