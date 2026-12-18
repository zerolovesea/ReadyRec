import type { components } from './contracts'

type Schema = components['schemas']
export type Table = Schema['Table']
export type Snapshot = Schema['Snapshot']
export type Flow = Schema['Flow']
export type Join = Flow['joins'][number]
export type UpdatePlan = Schema['UpdatePlan']
export type WorkbookChoice = Schema['WorkbookChoice']
export type UploadDeclaration = Schema['UploadDeclaration']
export type Stats = Schema['Stats']
export type Preview = Schema['Preview']
export type Check = Preview['checks'][number]
export type FeatureSummary = Schema['FeatureSummary']

// The editor uses explicit empty values for optional column pickers and numeric
// controls. The wire contract permits omission of unused parameters.
type WireNode = Schema['Recipe']['nodes'][number]
type OptionalNode = 'from_feature' | 'other_feature' | 'expression' | 'parameters'
export type FeatureNode = Required<Omit<WireNode, OptionalNode>> & Pick<WireNode, OptionalNode>
export type Operator = FeatureNode['op']
type OptionalTiming = 'train_percent' | 'valid_percent' | 'label_ready' | 'label_window_hours' | 'as_of'
export type Recipe = Required<Omit<Schema['Recipe'], 'nodes' | OptionalTiming>> &
  Pick<Schema['Recipe'], OptionalTiming> & { nodes: FeatureNode[] }
export type FeatureVersion = Omit<Schema['FeatureVersion'], 'recipe'> & { recipe: Recipe }

export type HiveAccess = Schema['HiveAccess']
export type HiveList = Schema['HiveList']
export type HiveTable = Schema['HiveTable']
export type HivePartition = Schema['HivePartition']
export type HiveProjection = Schema['HiveProjection']
export type HiveInput = Schema['HiveInput']
export type HiveSample = Schema['HiveSample']
