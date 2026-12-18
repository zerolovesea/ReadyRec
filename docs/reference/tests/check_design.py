# /// script
# requires-python = ">=3.12"
# dependencies = ["pyyaml==6.0.5", "jsonschema[format]==4.26.0", "openapi-spec-validator==0.8.5"]
# ///
"""执行 uv run tests/check_design.py。仅验证设计资产与独立算例，不启动应用。"""
import csv
import hashlib
import json
import re
import sqlite3
import tempfile
import sys
import unittest
from collections import Counter, defaultdict
from copy import deepcopy
from datetime import datetime
from pathlib import Path

import yaml
from jsonschema import Draft202012Validator as Schema, FormatChecker
from openapi_spec_validator import validate

ROOT = Path(__file__).resolve().parents[1]
DESIGN = ROOT.parent / '开源推荐系统-产品与技术设计.md'
API = yaml.safe_load((ROOT / 'api/readyrec.openapi.yaml').read_text())
MODEL = json.loads((ROOT / 'api/model-plan.schema.json').read_text())
EX = ROOT / 'examples'
# uv 独立运行脚本时只将 tests 加入模块路径，须先定位同仓的模型校验器。
sys.path.insert(0, str(ROOT))
from models.plan import check_plan  # noqa: E402


def fixture(path):
    return json.loads((EX / path).read_text())


def rows(path):
    with (EX / path).open(newline='') as f:
        return list(csv.DictReader(f))


def request(path, method='post'):
    return API['paths']['/v1/' + path][method]['requestBody']['content']['application/json']['schema']


def schema(node):
    return Schema({'components': API['components'], **node}, format_checker=FormatChecker())


class Contract(unittest.TestCase):
    def test_structure(self):
        validate(API)
        ops = {op['operationId'] for path in API['paths'].values()
               for op in path.values() if isinstance(op, dict) and 'operationId' in op}
        self.assertEqual(len(ops), 20)
        for route, token in [('feedback', 'IngestToken'), ('tables', 'IngestToken'),
                             ('recommendations', 'ServiceToken'), ('builds', 'AdminToken')]:
            route_def = API['paths']['/v1/' + route]['post']
            self.assertEqual(route_def.get('security', API['security']), [{token: []}])

    def test_examples(self):
        cases = {
            'datasets': ['related/dataset','multi_table/dataset', 'multi_table/refresh', 'api/mixed'],
            'builds': ['related/build','multi_table/build', 'multi_table/scenes', 'next_item/build', 'next_item/swap',
                       'related/raw_tags', 'related/with_features'],
            'recommendations': ['api/query'], 'feedback': ['api/feedback'], 'tables': ['api/push']
        }
        for path, files in cases.items():
            for fn in files:
                with self.subTest(fn=fn):
                    schema(request(path)).validate(fixture(fn + '.json'))
        schema(API['components']['schemas']['Result']).validate(fixture('api/result.json'))
        sources = yaml.safe_load((EX / 'api/sources.yaml').read_text())['sources']
        for src in fixture('api/mixed.json')['inputs']:
            if 'source_id' in src:
                self.assertEqual(src['columns'], sources[src['source_id']]['relations'][src['relation']]['columns'])

    def test_bad_requests(self):
        query = fixture('api/query.json')
        multi = fixture('multi_table/scenes.json')
        feedback = fixture('api/feedback.json')
        bad = [
            ('recommendations', query | {'subject_id': '001'}),
            ('recommendations', query | {'scene': 'X/Y'}),
            ('recommendations', query | {'top_k': 21}),
            ('recommendations', {'recent_item_ids': ['A', 'A']}),
            ('tables', fixture('api/push.json') | {'rows': [[1, 'abc']]}),
            ('feedback', feedback | {'events': []}),
            ('feedback', feedback | {'events': [feedback['events'][0] | {'position': 0}]}),
            ('feedback', feedback | {'subject_id': 'private'}),
            ('builds', multi | {'scenes': {'default': multi['strategy']}}),
            ('builds', multi | {'scenes': {c: multi['strategy'] for c in 'abcd'}}),
            ('builds', multi | {'training': {}}),
            ('builds', {k: v for k, v in fixture('next_item/build.json').items() if k != 'training'}),
            ('datasets', {'mode': 'materialize', 'inputs': [{'name': 'a', 'import_id': '1'}]}),
        ]
        for path, value in bad:
            with self.subTest(path=path, case=value):
                self.assertFalse(schema(request(path)).is_valid(value))

    def test_model_choices(self):
        item = fixture('next_item/swap.json')
        shape = schema(request('builds'))
        for choice in fixture('next_item/variants.json'):
            item['strategy']['next_model'] = choice
            shape.validate(item)
        for choice in [None, {'name': 'missing_version', 'params': {}},
                       {'name': '../bad', 'version': 1, 'params': {}},
                       {'name': 'next_dot', 'version': 1, 'params': {}, 'path': '/tmp/bad'}]:
            item['strategy']['next_model'] = choice
            self.assertFalse(shape.is_valid(item))
        item = fixture('next_item/swap.json')
        item['strategy']['recall'] = ['transition_count','category']
        self.assertFalse(shape.is_valid(item))
        plan = fixture('advanced/plan.json')
        home = plan['scenes']['home']
        home['recall'][0] = {'name':'two_tower','version':1,'params':{'dim':64}}
        home['ranker'] = {'name':'mmoe','version':1,'params':{'experts':4}}
        Schema(MODEL).validate(plan)
        del home['ranker']['version']
        self.assertFalse(Schema(MODEL).is_valid(plan))

    def test_advanced(self):
        Schema.check_schema(MODEL)
        check = Schema(MODEL, format_checker=FormatChecker())
        plan = fixture('advanced/plan.json')
        check.validate(plan)
        times = [datetime.fromisoformat(plan['split'][k]) for k in
                 ['train_end', 'valid_end', 'test_end', 'complete_through']]
        self.assertTrue(times[0] < times[1] < times[2] <= times[3])
        p = {'click': .6, 'complete': .3, 'dismiss': .02}
        for scene, expected in [('home', .34), ('continue_listening', .31)]:
            utility = plan['scenes'][scene]['utility']
            self.assertEqual(set(utility), set(plan['tasks']))
            self.assertAlmostEqual(sum(p[t] * utility[t] for t in utility), expected)
        self.assertFalse(check.is_valid(plan | {'history': plan['history'] | {'scope': 'session'}}))
        wrong = deepcopy(plan)
        wrong['scenes']['home']['ranker'] = 'lr'
        self.assertFalse(check.is_valid(wrong))
        self.assertFalse(schema(request('builds')).is_valid(plan))

    def test_plan_semantics(self):
        capabilities = {'subject','events','content','mature_exposures','joint_training',
                        'local_llm','public_text','semantic_vectors','online','torch'}
        check = Schema(MODEL, format_checker=FormatChecker())
        plan = fixture('advanced/plan.json')
        text = fixture('advanced/semantic.json')
        for config in [plan,text]:
            check.validate(config)
            check_plan(config, capabilities)
        for config, missing, code in [
                (plan,'subject','HISTORY_REQUIRED'), (plan,'events','HISTORY_REQUIRED'),
                (plan,'joint_training','SHARING_DENIED'),
                (plan,'mature_exposures','INSUFFICIENT_LABELS'),
                (text,'local_llm','RERANK_UNAVAILABLE'),
                (text,'semantic_vectors','SEMANTIC_INPUT_REQUIRED')]:
            with self.assertRaisesRegex(ValueError,code):
                check_plan(config, capabilities-{missing})
        for field, value, code in [
                ('utility', {'click':1,'dismiss':1},'INVALID_OBJECTIVE'),
                ('ranker', {'name':'lr','version':1,'params':{}}, 'INVALID_OBJECTIVE'),
                ('ranker', 'mmoe', 'INCOMPATIBLE_HEADS'),
                ('recall',['gru',{'name':'gru','version':1,'params':{}}], 'DUPLICATE_RECALL')]:
            candidate = deepcopy(plan)
            candidate['scenes']['home'][field] = value
            check.validate(candidate)
            with self.assertRaisesRegex(ValueError,code):
                check_plan(candidate, capabilities)
        bad = deepcopy(plan)
        bad['split']['test_end'] = bad['split']['train_end']
        with self.assertRaisesRegex(ValueError,'INVALID_SPLIT'):
            check_plan(bad, capabilities)
        with self.assertRaisesRegex(ValueError,'DELIVERY_MISMATCH'):
            check_plan(text | {'history':dict(text['history'],scope='session',max_sessions=1)},capabilities)

    def test_warehouse_and_delivery_contract(self):
        cfg = yaml.safe_load((EX / 'warehouse/connectors.yaml').read_text())
        data = fixture('warehouse/dataset.json')
        build = fixture('warehouse/build.json')
        send = fixture('warehouse/delivery.json')
        for name, spec in [('datasets',data),('builds',build),('deliveries',send)]:
            schema(request(name)).validate(spec)
        for ref in data['inputs']:
            group = cfg['sources'][ref['source_id']]
            relation = group['relations'][ref['relation']]
            self.assertEqual(ref['columns'], relation['columns'])
            batch = cfg['batches'][ref['batch_id']]
            self.assertEqual(batch['observed_at'], data['observed_at'])
            origin = relation.get('source',ref['source_id']+'.'+ref['relation'])
            self.assertIn(origin,batch['sources'])
        target = cfg['sinks'][send['sink_id']]
        self.assertIn(send['mode'],target['modes'])
        self.assertIn(send['scene'],target['scenes'])
        self.assertIn(send['by'],target['by'])
        self.assertLessEqual(send['top_k'],target['max_k'])
        self.assertTrue(API['paths']['/v1/deliveries']['post']['parameters'][0]['required'])
        for extra in [{'sql':'x'},{'path':'file'},{'mode':'truncate'},{'top_k':21},
                      {'business_date':'2026-02-30'}]:
            self.assertFalse(schema(request('deliveries')).is_valid(send | extra))
        receipt = {'delivery_id':'out_14','spec':send,'status':'committed',
                   'digest':'a'*64,'row_count':48}
        response = schema(API['components']['schemas']['Delivery'])
        self.assertFalse(response.is_valid(receipt))
        response.validate(receipt | {'receipt':'confirmed'})

    def test_course_workflow(self):
        spec = fixture('course_home/task.json')
        plan = spec['model_plan']
        check = Schema(MODEL, format_checker=FormatChecker())
        check.validate(plan)
        caps = {'subject','events','content','group'}
        check_plan(plan, caps)
        self.assertFalse(schema(request('builds')).is_valid(spec))
        self.assertEqual(len(plan['tasks']), 0)
        self.assertEqual(spec['source']['as_of'], plan['split']['complete_through'])
        roles = spec['source']['relations']
        for role in roles.values():
            fields = set(rows('course_home/' + role['table'] + '.csv')[0])
            self.assertTrue({v for k,v in role.items() if k not in ('active','table')} <= fields)
        cols = set()
        for step in spec['features']:
            self.assertTrue(set(step.get('inputs',[])) <= cols)
            self.assertNotIn(step['name'],cols)
            cols.add(step['name'])
        cfg = plan['scenes'][spec['scene']]
        self.assertEqual(len(cfg['recall_limits']),len(cfg['recall']))
        self.assertGreaterEqual(cfg['pool_size'],spec['top_k'])
        with self.assertRaisesRegex(ValueError, 'MISSING_GROUP'):
            check_plan(plan,caps-{'group'})
        for key, value, error in [('recall_limits',[100],'INVALID_RECALL_LIMITS'),
                                  ('fallback','empty','INVALID_FALLBACK')]:
            broken = deepcopy(plan)
            broken['scenes']['home'][key] = value
            with self.assertRaisesRegex(ValueError,error):
                check_plan(broken,caps)
        anon = deepcopy(plan)
        anon['history'].update(scope='session',max_sessions=1)
        with self.assertRaisesRegex(ValueError,'HISTORY_REQUIRED'):
            check_plan(anon,caps)
        supervised = deepcopy(plan)
        supervised['tasks'] = {'study':{'window_s':86400,'loss_weight':1}}
        supervised['scenes']['home'].update(ranker='lr',utility={'study':1})
        check.validate(supervised)
        with self.assertRaisesRegex(ValueError,'INSUFFICIENT_LABELS'):
            check_plan(supervised,caps)
        check_plan(supervised,caps | {'mature_exposures'})

    def test_model_runtimes(self):
        plan = fixture('advanced/native.json')
        check = Schema(MODEL, format_checker=FormatChecker())
        base = {'subject','content','events','mature_exposures'}
        check.validate(plan)
        check_plan(plan, base | {'lightgbm'})
        with self.assertRaisesRegex(ValueError, 'MODEL_UNAVAILABLE'):
            check_plan(plan, base)
        home = plan['scenes']['home']
        home['ranker']['params']['num_leaves'] = 1
        with self.assertRaisesRegex(ValueError,'INVALID_MODEL_PARAMS'):
            check_plan(plan, base | {'lightgbm'})
        descriptor = fixture('custom_go/descriptor.json')
        catalog = API['paths']['/v1/models']['get']['responses']['200']
        schema(catalog['content']['application/json']['schema']).validate([descriptor])
        params = {'epochs':40}
        Schema(descriptor['params_schema']).validate(params)
        home['ranker'] = dict(name=descriptor['name'],version=descriptor['version'],params=params)
        check.validate(plan)
        check_plan(plan, base | {'custom_lr'})
        home['ranker'] = 'xgboost'
        home['recall'] = ['recbole_sasrec']
        check.validate(plan)
        with self.assertRaisesRegex(ValueError,'MODEL_UNAVAILABLE'):
            check_plan(plan, base | {'xgboost'})
        check_plan(plan, base | {'xgboost','torch','recbole'})

    def test_control_actions(self):
        for route, method, data in [
            ('live','put',{'action':'publish','build_id':'b1','expected_generation':0,'confirmed_catalog_digest':'a'*64}),
            ('blocks','put',{'item_id':'002','blocked':True,'expected_generation':1}),
            ('live','put',{'action':'rollback','expected_generation':3}),
            ('previews','post',{'build_id':'b1','query':{'seed_item_id':'001','top_k':3}}),
        ]:
            schema(request(route, method)).validate(data)
        self.assertFalse(schema(request('live','put')).is_valid({'action':'rollback'}))

    def test_local_references(self):
        for file in [ROOT.parent.parent / 'README.md', DESIGN, *ROOT.rglob('*.md')]:
            if 'node_modules' in file.parts:
                continue
            data = file.read_text()
            self.assertEqual(data.count(chr(96) * 3) % 2, 0, file)
            data = re.sub(r'^`{3}[^\n]*\n.*?^`{3}$', '', data, flags=re.M | re.S)
            for link in re.findall(r'\]\(([^)\s]+)\)', data):
                if '://' in link:
                    continue
                filename, _, anchor = link.partition('#')
                target = file.parent / filename if filename else file
                self.assertTrue(target.exists(), (file, link))
                if anchor:
                    # 主文档含内部附录，断言失败时只显示缺失的锚点。
                    self.assertTrue(f'id="{anchor}"' in target.read_text(), anchor)

    def test_unified_design(self):
        public_sections = DESIGN.read_text().split('<a id="internal-appendices">', 1)[0]
        index = public_sections.split('<a id="api-index">', 1)[1].split('<a id="schema-index">', 1)[0]
        rows = re.findall(r'^\| `(GET|POST|PUT|DELETE|PATCH) ([^`]+)` \| (\w+) \|', index, re.M)
        expected = []
        for api in [API, yaml.safe_load((ROOT / 'api/batch.openapi.yaml').read_text())]:
            for path, methods in api['paths'].items():
                for verb, operation in methods.items():
                    if isinstance(operation, dict) and 'operationId' in operation:
                        expected.append((verb.upper(), path, operation['operationId']))
        self.assertCountEqual(rows, expected)
        example = public_sections.split('<a id="schema-index">', 1)[1].split('```json', 1)[1].split('```', 1)[0]
        self.assertEqual(json.loads(example), fixture('course_home/warehouse-task.json'))

    def test_implementation_dispatch(self):
        guide = (ROOT / 'implementation.md').read_text()
        section = guide.split('### 2.2', 1)[1].split('### 2.3', 1)[0]
        for version, api in [('v1', API), ('v2', BatchContract.api)]:
            rows = [line.split('|')[1] for line in section.splitlines()
                    if line.startswith('| ' + version + ' ')]
            documented = re.findall(r'`(\w+)`', ' '.join(rows))
            defined = [op['operationId'] for path in api['paths'].values()
                       for op in path.values() if isinstance(op, dict) and 'operationId' in op]
            self.assertCountEqual(documented, defined)


class SparkJobContract(unittest.TestCase):
    """只验证集群内部信封，资源引用和权限由提交端及作业入口重验。"""

    spec = json.loads((ROOT / 'api/spark-job.schema.json').read_text())
    validator = Schema(spec, format_checker=FormatChecker())

    def setUp(self):
        self.job = fixture('warehouse/predict-job.json')

    def accepts(self, job):
        if not self.validator.is_valid(job):
            return False
        # JSON Schema 不比较兄弟字段。稳定的桶序也用于计算重试指纹。
        b = job['buckets']
        return b == 'all' or (b == sorted(b) and b[-1] < job['bucket_count'])

    def test_job_binding(self):
        Schema.check_schema(self.spec)
        task = fixture('course_home/warehouse-task.json')
        self.assertEqual(self.job['as_of'], task['source']['as_of'])
        self.assertEqual(self.job['goal'], task['goal'])
        for name, key in [('buckets', 'bucket_count'), ('budget_ref', 'budget_ref')]:
            self.assertEqual(task['execution'][name], self.job[key])
        self.assertTrue(self.accepts(dict(self.job, mode='production')))
        self.assertTrue(self.accepts(dict(self.job, buckets=[0, 255])))
        for change in [dict(owner='dataset'), dict(input_digest='edited'), dict(sql='select 1'),
                       dict(buckets=[]), dict(buckets=[1, 1]), dict(buckets=[3, 0]),
                       dict(buckets=[256]), dict(buckets=[-1]), dict(as_of='yesterday')]:
            with self.subTest(change=change):
                self.assertFalse(self.accepts({**self.job, **change}))
        del self.job['model_ref']
        self.assertFalse(self.accepts(self.job))

    def test_training_and_retry(self):
        job = dict(self.job, phase='fit', owner='model')
        self.assertFalse(self.accepts(job))
        del job['model_ref'], job['model_digest']
        self.assertTrue(self.accepts(job))
        self.assertFalse(self.accepts(dict(job, buckets=[0])))
        self.assertTrue(self.accepts(dict(job, phase='prepare', owner='dataset')))

    def test_isolation(self):
        for change in [dict(goal='subject_score'), dict(scope='subset', scope_ref='list_1')]:
            self.assertTrue(self.accepts({**self.job, **change}))
            self.assertFalse(self.accepts({**self.job, **change, 'mode': 'production'}))
        self.assertFalse(self.accepts(dict(self.job, scope='subset')))
        self.assertFalse(self.accepts(dict(self.job, scope_ref='list_1')))

    @staticmethod
    def fingerprint(job):
        keep = ('format', 'owner', 'owner_id', 'phase', 'goal', 'mode', 'scope', 'bucket_count')
        fields = {k: v for k, v in job.items() if k in keep or k.endswith('_digest')}
        elapsed = datetime.fromisoformat(job['as_of']) - datetime.fromisoformat('1970-01-01T00:00:00Z')
        fields['as_of_us'] = (elapsed.days * 86400 + elapsed.seconds) * 1_000_000 + elapsed.microseconds
        encoded = json.dumps(fields, separators=(',', ':'), sort_keys=True).encode()
        return hashlib.sha256(encoded).hexdigest()

    def test_retry_fingerprint(self):
        golden = '6c5fe010cacb8274d9a114beb46b322e7550a08fa22b949bfe241027206abd45'
        self.assertEqual(self.fingerprint(self.job), golden)
        self.assertIn(golden, DESIGN.read_text())
        retry = dict(self.job, attempt_id='attempt_18', output_ref='scratch_18',
                     buckets=[0, 7], as_of='2026-11-30T16:00:00Z')
        self.assertEqual(self.fingerprint(retry), golden)
        for change in [dict(model_digest='3' * 64), dict(grant_digest='4' * 64),
                       dict(bucket_count=512), dict(as_of='2026-11-30T16:00:00.000001Z')]:
            self.assertNotEqual(self.fingerprint({**retry, **change}), golden)

    def test_result_reconciliation(self):
        # 模拟补算 0、7 两桶。只核元数据，实际字节和授权仍须在数据域验证。
        spec = json.loads((ROOT / 'api/spark-result.schema.json').read_text())
        Schema.check_schema(spec)
        validator = Schema(spec)
        job = dict(self.job, buckets=[0, 7])
        expected = {(role, b) for role in ('candidates', 'results', 'coverage') for b in job['buckets']}
        fingerprint = self.fingerprint(job)
        response = dict(format=1, attempt_id=job['attempt_id'], phase=job['phase'],
                        fingerprint=fingerprint, counts={'processed': 1}, metrics_ref='stats_17',
                        roles=[dict(role=r, bucket=b, relative_path=f'{r}/{b}.json',
                                    rows=int(b == 0), bytes=128 if b == 0 else 0, digest='7' * 64)
                               for r, b in sorted(expected)])

        def matches(data):
            if not validator.is_valid(data):
                return False
            if data['attempt_id'] != job['attempt_id'] or data['phase'] != job['phase']:
                return False
            rows = data['roles']
            return (data['fingerprint'] == fingerprint and len(rows) == len(expected)
                    and {(r['role'], r['bucket']) for r in rows} == expected
                    and len({r['relative_path'] for r in rows}) == len(rows))

        self.assertTrue(matches(response))
        for change in [dict(attempt_id='other'), dict(fingerprint='0' * 64), dict(phase='prepare'),
                       dict(roles=response['roles'][:-1]), dict(roles=response['roles'] * 2)]:
            self.assertFalse(matches({**response, **change}))
        for change in [dict(bucket=3), dict(relative_path='../escaped.json'),
                       dict(relative_path=response['roles'][1]['relative_path']),
                       dict(role='wrong'), dict(bytes=-1), dict(digest='invalid')]:
            damaged = deepcopy(response)
            damaged['roles'][0].update(change)
            self.assertFalse(matches(damaged))


class BatchContract(unittest.TestCase):
    api = yaml.safe_load((ROOT/'api/batch.openapi.yaml').read_text())
    task = json.loads((ROOT/'api/course-task.schema.json').read_text())
    task['properties']['model_plan'] = {**MODEL, '$defs': MODEL['$defs']}
    task['$defs'] = MODEL['$defs']
    caps = {'subject','content','group','events'}
    installed = {('recall',name,1,phase,engine) for phase in ('fit','score')
                 for name in ('content','popular','item_cf') for engine in ('go','spark')}

    def shape(self,key):
        return Schema({'components':self.api['components'],'$ref':'#/components/schemas/'+key},
                      format_checker=FormatChecker())

    def test_batch_structure(self):
        validate(self.api)
        Schema.check_schema(self.task)
        for key in ['Live','ChangeLive','Block','Delivery','DeliverySpec']:
            if key in API['components']['schemas']:
                self.assertEqual(API['components']['schemas'][key], self.api['components']['schemas'][key])
        for key,route in [('ChangeLive','live'),('Block','blocks')]:
            self.assertEqual(request(route,'put'),self.api['components']['schemas'][key])
        self.assertNotIn('/v2/builds',self.api['paths'])
        for path in ['course_home/task.json','course_home/warehouse-task.json','course_home/number-task.json']:
            cfg=fixture(path)
            Schema(self.task,format_checker=FormatChecker()).validate(cfg)
            self.shape('Prepare').validate({k:cfg[k] for k in ('source','execution','features','samples')})
            self.shape('Fit').validate(dict(kind='experiment',plan=cfg['model_plan'],
                training_cutoff=cfg['model_plan']['split']['train_end']))
            self.shape('Predict').validate(dict(dataset_id='today',model_id='m1',
                as_of=cfg['source']['as_of'],scenes=['home'],top_k=20))
            self.shape('DeliverySpec').validate(dict(**cfg['output'],scene='home',top_k=20,
                expected_generation=2,build_id='b1'))
        self.assertFalse(self.shape('Build').is_valid(dict(build_id='b',stage='save',progress=100,status='ready')))
        self.assertFalse(self.shape('ChangeLive').is_valid(dict(build_id='b',expected_generation=1,action='publish')))

    def test_task_guardrails(self):
        from models.course import validate_task
        cfg=fixture('course_home/warehouse-task.json')

        def check(task):
            validate_task(task, self.caps, self.installed)

        check(cfg)
        number=fixture('course_home/number-task.json')
        check(number)
        del number['source']['relations']['signals']
        self.assertRaisesRegex(ValueError,'MISSING_SOURCE',check,number)
        self.assertRaisesRegex(ValueError,'HISTORY_UNPROVEN',check,fixture('course_home/task.json'))
        self.assertRaisesRegex(ValueError,'MODEL_UNAVAILABLE',validate_task,cfg,self.caps,set())
        for field,value,code in [('event_key','number','MISSING_BINDING'),
                ('valid_until',cfg['source']['as_of'],'INVALID_CUTOFF'),('window_days',10,'INVALID_WINDOW')]:
            bad=deepcopy(cfg)
            bad['source'][field]=value
            self.assertRaisesRegex(ValueError,code,check,bad)
        bad=deepcopy(cfg)
        del bad['source']['relations']['interactions']['available_at']
        self.assertRaisesRegex(ValueError,'HISTORY_UNPROVEN',check,bad)
        bad=deepcopy(cfg)
        bad['features'][-1]['inputs'][0]='future'
        self.assertRaisesRegex(ValueError,'MISSING_FEATURE',check,bad)
        bad=deepcopy(cfg)
        bad['features'][0]['sql']='not permitted'
        self.assertFalse(Schema(self.task).is_valid(bad))

    def test_feature_binding(self):
        from models.course import validate_task

        cfg = fixture('course_home/warehouse-task.json')
        for column in ('dim_course', '1'):
            bad = deepcopy(cfg)
            bad['features'][1]['column'] = column
            self.assertRaisesRegex(ValueError, 'UNKNOWN_COLUMN', validate_task,
                                   bad, self.caps, self.installed)
        bad = deepcopy(cfg)
        bad['features'][-1]['inputs'] = ['topics', 'topics']
        self.assertRaisesRegex(ValueError, 'MISSING_FEATURE', validate_task,
                               bad, self.caps, self.installed)
        del cfg['source']['relations']['interactions']['session']
        validate_task(cfg, self.caps, self.installed)

    def test_scene_reports(self):
        report=schema(API['components']['schemas']['SceneReport'])
        base=dict(scene='home',entries=['subject_id'],covered_count=0,matched_subjects=0,limited_count=0)
        report.validate(base)
        self.assertFalse(report.is_valid(dict(**base,training_digest='a'*64)))
        tr=dict(reused=False,train_pairs=1,valid_pairs=1,excluded_valid_pairs=0,test_pairs=1,
                excluded_events=0,cold_pairs=0,test_start='2026-11-01T00:00:00Z',
                test_end='2026-11-02T00:00:00Z',counts=dict(hit_rate_at_5=1,mrr_at_5=1))
        self.assertFalse(report.is_valid(dict(**base,training=tr)))
        report.validate(dict(**base,training=tr,training_digest='b'*64))

    def test_installed_heads(self):
        from models.plan import check_installed
        plan=fixture('advanced/plan.json')
        caps=self.caps|{'torch','joint_training','mature_exposures'}
        catalog={('recall',k,1) for k in ['item_cf','hier_gru','two_tower','sasrec','content']}
        check_installed(plan,caps,catalog|{('rank','shared_bottom',1)})
        for scene in plan['scenes'].values():
            scene['ranker']='ple'
        self.assertRaisesRegex(ValueError,'MODEL_UNAVAILABLE',check_installed,plan,caps,catalog)


class BatchStore(unittest.TestCase):
    def setUp(self):
        self.db=sqlite3.connect(':memory:')
        self.addCleanup(self.db.close)
        self.q=self.db.execute
        for path in sorted((ROOT/'db').glob('00[12]*sql')):
            self.db.executescript(path.read_text())
        self.q("""INSERT INTO datasets(dataset_id,mode,spec,status,stage,progress,digest,
          report,observed_us,valid_until_us,created_us,actor,request_hash)
          VALUES ('ds','materialize','{}','ready','seal',100,'digest','{}',1,99,2,'admin','h')""")
        for k in ['a','b','c']:
            self.q("""INSERT INTO builds(build_id,dataset_id,status,stage,progress,mapping,strategy,
              observed_us,valid_until_us,catalog_digest,sha256,report,created_us,actor,request_hash)
              VALUES (?,'ds','ready','save',100,'{}','{}',1,99,?,'h','{}',3,'admin','h')""",(k,'d'*64))
        self.q("UPDATE workspace SET enabled=1,active_id='a',catalog_id='a',generation=1")
        self.db.executescript((ROOT/'db/003_batch.sql').read_text())
        self.publish=(ROOT/'db/publish.sql').read_text()
        self.q('UPDATE builds SET catalog_complete=1')

    def send(self,name,gen,d='d'):
        return self.q(self.publish,dict(target=name,expected=gen,confirmed=d*64,now=4)).rowcount

    def test_paused_publication(self):
        self.assertEqual(self.q('SELECT enabled,generation FROM workspace').fetchone(),(0,2))
        self.assertEqual(self.send('b',2,'f'),0)
        self.assertEqual(self.send('b',2),1)
        self.assertEqual(self.q('SELECT enabled FROM workspace').fetchone()[0],0)
        self.assertEqual(self.send('c',2),0)
        self.q("INSERT INTO retired VALUES('c',3,'rollback')")
        self.assertEqual(self.send('c',3),0)
        self.assertEqual(self.q('pragma foreign_key_check').fetchall(),[])

    def test_approval_and_invalidation(self):
        self.q("UPDATE datasets SET protocol=2,feature_digest='x'")
        self.q("""INSERT INTO models(model_id,dataset_id,kind,status,plan,engine,training_cutoff_us,
        feature_digest,training_digest,digest,report,actor,idem_key,request_hash,created_us)
        VALUES ('m','ds','production','ready','{}','go',2,'x','t',?,'{}','a','k','h',3)""",('f'*64,))
        self.q("UPDATE builds SET model_id='m'")
        self.assertEqual(self.send('b',2),0)
        self.q("UPDATE models SET approval='approved',reviewed_by='admin',reviewed_us=4")
        self.assertEqual(self.send('b',2),1)
        self.q("INSERT INTO invalidations VALUES ('model/m','withdraw',5,'pending')")
        self.assertEqual(self.send('c',3),0)

    def test_incomplete_and_frozen(self):
        self.q("""INSERT INTO manifests(manifest_id,dataset_id,role,spec,fingerprint,expected_parts)
                   VALUES('f','ds','features','{}','x',2)""")
        put="INSERT INTO parts VALUES ('f',?,'a','blob',1,10,?)"
        seal="UPDATE manifests SET digest=?,sealed_us=3"
        self.q(put,(0,'f'*64))
        with self.assertRaises(sqlite3.IntegrityError):
            self.q(seal,('a'*64,))
        self.q(put,(1,'a'*64))
        self.q(seal,('a'*64,))
        for sql in ['DELETE FROM parts','UPDATE parts SET rows=0','UPDATE manifests SET sealed_us=NULL']:
            with self.assertRaises(sqlite3.IntegrityError):
                self.q(sql)

    def test_remote_attempt_and_ledger(self):
        add="INSERT INTO attempts VALUES(?,'dataset/d','prepare',0,'spark',NULL,'h',5,'registered')"
        self.q(add,('a',))
        self.q("UPDATE attempts SET state='reconciling'")
        with self.assertRaises(sqlite3.IntegrityError):
            self.q(add,('b',))
        self.q("UPDATE attempts SET state='failed'")
        self.q(add,('b',))
        self.q("INSERT INTO lineage VALUES ('dataset/d','model/m'),('model/m','build/b'),('build/b','download/d')")
        self.assertEqual(self.q("""WITH RECURSIVE affected(x) AS (VALUES('dataset/d') UNION
            SELECT child FROM lineage JOIN affected ON parent=x)
            SELECT count(*) FROM affected""").fetchone()[0],4)


class ReferenceMath(unittest.TestCase):
    def test_four_tables(self):
        dictionary = {r['代码']: r['名称'] for r in rows('multi_table/topics.csv')}
        self.assertEqual(fixture('api/push.json')['rows'], [list(x) for x in dictionary.items()])
        tags, people = defaultdict(set), defaultdict(set)
        for r in rows('multi_table/links.csv'):
            tags[r['资源号']].add(dictionary[r['主题码']])
        self.assertEqual(sum(map(len, tags.values())), 6)
        public = {r['资源号'] for r in rows('multi_table/catalog.csv') if r['在播'] == '是'}
        aliases = fixture('multi_table/dataset.json')['outputs']['subjects']['extract']['dictionary']
        for r in rows('multi_table/people.csv'):
            profile = people[r['访客号']]
            if r['兴趣']:
                profile.add(aliases.get(r['兴趣'], r['兴趣']))

        def rank(terms, skip=()):
            scores = {k: len(terms & tags[k]) / len(terms | tags[k])
                      for k in public.difference(skip) if terms & tags[k]}
            return sorted(scores, key=lambda k: (-scores[k], k))

        self.assertEqual({k: rank(u) for k, u in people.items()}, fixture('multi_table/expected.json'))
        self.assertEqual(rank(tags['A'], 'A'), [r['item_id'] for r in fixture('api/result.json')['items']])
        self.assertEqual(rank(tags['A'], ['A', 'B']), ['C'])

    def test_single_table(self):
        items = rows('related/items.csv')
        columns = fixture('related/dataset.json')['outputs']['catalog']['mapping']
        flag = columns['availability']
        live = {r[columns['item_id']]:r for r in items if r[flag['column']]==flag['active']}
        def words(key):
            name = live[key][columns['title']]
            return {name[i:i+2] for i in range(len(name)-1)}
        a, b = words('001'), words('002')
        self.assertEqual(len(a & b) / len(a | b), 0.6)

        def same_category(key):
            return live[key][columns['category_id']] == live['001'][columns['category_id']]

        title = [k for k in live if k != '001' and a & words(k)]
        category = [k for k in live if k != '001' and same_category(k)]
        pool = list(dict.fromkeys(title + category))
        self.assertEqual(pool, ['002','003'])
        self.assertEqual([i for i in pool if i != '002'], ['003'])

    def test_tag_stats(self):
        tag = fixture('related/raw_tags.json')['mapping']['features'][0]
        rule = tag['extract']
        sep = '[' + re.escape(''.join(rule['separators'])) + ']'
        tags = {}
        drops = duplicates = 0
        for row in rows('related/raw_tags.csv'):
            terms = [t.split(rule['leaf_after'])[-1] for t in re.split(sep,row[tag['column']]) if t]
            mapped = [rule['dictionary'][t] for t in terms]
            drops += mapped.count(None)
            clean = {x for x in mapped if x is not None}
            duplicates += len(mapped) - mapped.count(None) - len(clean)
            tags[row['资源编号']] = clean
        stats = dict(key=tag['key'],rows_with_tags=sum(map(bool,tags.values())),
                     empty_rows=sum(not t for t in tags.values()),review_rows=0)
        fields = API['components']['schemas']['Dataset']['properties']['report']['properties']
        schema(fields['tag_stats']).validate([stats])
        self.assertEqual((stats['rows_with_tags'],stats['empty_rows'],drops,duplicates),(5,3,2,1))
        self.assertEqual(tags['R01'],tags['R02'])
        self.assertFalse(tags['R05'] | tags['R07'])

    def test_rank_before_group_cap(self):
        cfg = fixture('related/with_features.json')
        features = {f['key']:f for f in cfg['mapping']['features']}
        rule = cfg['strategy']['rank'][0]
        mapping = cfg['mapping']
        rows_by_id = {r[mapping['item_id']]:r for r in rows('related/with_features.csv')
                      if r[mapping['availability']['column']]==mapping['availability']['active']}
        def terms(key):
            token = features['topics']
            return set(rows_by_id[key][token['column']].split(token['separator']))
        base = terms('A01')
        scores = {}
        for key, row in rows_by_id.items():
            other = terms(key)
            if key=='A01' or not base & other:
                continue
            sim = len(base & other)/len(base | other)
            val = float(row[features[rule['feature']]['column']] or 0)
            scores[key] = (sim + rule['weight']*val)/(1+rule['weight'])
        self.assertEqual(scores, {'A03':0.725,'A04':0.65,'A02':0.6,'A07':0.25})
        kept, counts = [], Counter()
        for key in sorted(scores, key=lambda k:(-scores[k],k)):
            group = rows_by_id[key][mapping['group_id']]
            if counts[group] < cfg['strategy']['max_per_group']:
                kept.append(key)
                counts[group] += 1
        self.assertEqual(kept,['A03','A02','A07'])

    def test_session_split(self):
        events = rows('next_item/events.csv')
        self.assertEqual(len(events), 640)
        def pairs(data):
            grouped = defaultdict(list)
            for e in data:
                grouped[e['匿名会话']].append((e['发生时间'], e['内容编号']))
            return [(seq[0][1], seq[1][1]) for seq in sorted(map(sorted, grouped.values())) if len(seq) == 2]
        self.assertEqual(len(pairs(events[:319])) + len(pairs(events[319:])), 319)
        data = pairs(events)
        a, b = 70 * len(data) // 100, 85 * len(data) // 100
        self.assertEqual([a, b-a, len(data)-b], [224, 48, 48])
        counts = defaultdict(Counter)
        for x, y in data[:a]:
            counts[x][y] += 1
        self.assertEqual(sum(counts[x].most_common(1)[0][0] == y for x, y in data[b:]), 48)

    def test_warehouse_baseline(self):
        catalog = {r['内容编号']:r['栏目'] for r in rows('next_item/catalog.csv')}
        sessions = defaultdict(list)
        for r in rows('next_item/events.csv'):
            sessions[r['匿名会话']].append((r['发生时间'],r['内容编号']))
        ordered = sorted(sorted(events) for events in sessions.values())
        counts = defaultdict(Counter)
        for (_,x),(_,y) in ordered[:len(ordered)*70//100]:
            counts[x][y] += 1
        k = fixture('warehouse/delivery.json')['top_k']
        result = {}
        for seed, group in catalog.items():
            behavior = sorted(counts[seed],key=lambda item:(-counts[seed][item],item))
            same = sorted(i for i,g in catalog.items() if g==group and i!=seed)
            # The example has exactly one transition target per seed.
            self.assertEqual(len(behavior),1)
            result[seed] = list(dict.fromkeys(behavior+same))[:k]
            self.assertNotIn(seed,result[seed])
        self.assertEqual(result['T00'],['T03','T01','T02'])
        self.assertEqual(sum(map(len,result.values())),48)

    def test_vector_budget(self):
        def cost(n):
            return n * (n - 1) // 2 * 128

        self.assertEqual(cost(10000), 6_399_360_000)
        self.assertTrue(cost(559) <= 20_000_000 < cost(560))


class AdvancedBoundaries(unittest.TestCase):
    def setUp(self):
        self.case = fixture('advanced/boundaries.json')
        self.plan = fixture('advanced/plan.json')

    def test_sessions(self):
        spec = self.plan['history']
        pred = self.case['prediction']
        history = []
        last = None
        for user, stamp, item in self.case['events']:
            time = datetime.fromisoformat(stamp)
            if user != pred['subject'] or time >= datetime.fromisoformat(pred['at']):
                continue
            if last is None or (time-last).total_seconds() >= 60 * spec['gap_minutes']:
                history.append([])
            history[-1].append(item)
            last = time
        self.assertEqual(history, pred['expected'])
        pairs = [(a, b) for session in history for a, b in zip(session, session[1:])]
        self.assertEqual(pairs, [('A','B'), ('D','E')])

    def test_maturity(self):
        case = self.case['labels']
        t = datetime.fromisoformat(case['shown_at'])
        self.assertLess(datetime.fromisoformat(case['feature']['occurred']), t)
        self.assertGreater(datetime.fromisoformat(case['feature']['available']), t)
        self.assertEqual(set(case['returned']) - set(case['shown']), {'B'})
        for stamp, y, mask in case['as_of']:
            elapsed = (datetime.fromisoformat(stamp) - t).total_seconds()
            calculated = []
            for action in ('click','complete'):
                end = self.plan['tasks'][action]['window_s']
                hit = any(item in case['shown'] and a == action and
                          0 <= (datetime.fromisoformat(s)-t).total_seconds() < end
                          for item, a, s in case['actions'])
                calculated.append((int(hit and elapsed >= end), int(elapsed >= end)))
            self.assertEqual(calculated, list(zip(y, mask)))

    def test_code_roundtrip(self):
        case = self.case['codes']
        items = {tuple(code): item for item, code in case['items'].items()}
        self.assertEqual(len(items), len(case['items']))
        output = []
        for code in case['generated']:
            item = items.get(tuple(code))
            if item and item not in output and item not in case['blocked']:
                output.append(item)
        self.assertEqual(output, case['expected'])


class Storage(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.db = sqlite3.connect(Path(folder.name) / 'readyrec.sqlite')
        self.addCleanup(self.db.close)
        self.db.executescript((ROOT / 'db/001_initial.sql').read_text())
        self.sql = self.db.execute
        self.assertEqual(self.sql('PRAGMA journal_mode').fetchone()[0], 'wal')
        self.assertEqual(self.sql('PRAGMA user_version').fetchone()[0], 1)

    def tearDown(self):
        self.assertEqual(self.sql('PRAGMA foreign_key_check').fetchall(), [])
        self.assertEqual(self.sql('PRAGMA integrity_check').fetchall(), [('ok',)])

    def test_blocks_and_publication(self):
        self.sql("""INSERT INTO datasets(dataset_id,mode,spec,status,stage,progress,digest,
          report,observed_us,valid_until_us,created_us,actor,request_hash)
          VALUES ('ds','materialize','{}','ready','seal',100,'digest','{}',1,99,2,'admin','h')""")
        for n, build in enumerate(['a', 'b']):
            self.sql("""INSERT INTO builds(build_id,dataset_id,status,stage,progress,mapping,strategy,
              observed_us,valid_until_us,catalog_digest,sha256,report,created_us,actor,request_hash)
              VALUES (?,'ds','ready','save',100,'{}','{}',1,99,'d','h','{}',?,'admin','h')""", (build,n+3))
            for item, live in [('002', 1), ('003', int(build == 'a')), ('004', int(build == 'b'))]:
                self.sql("INSERT INTO items VALUES(?,?,NULL,NULL,NULL,?,'{}','{}',NULL)", (build,item,live))
        publish = """UPDATE workspace SET previous_id=active_id,active_id=:b,catalog_id=:b,
          generation=generation+1,enabled=1 WHERE singleton=1 AND generation=:expected"""
        self.assertEqual(self.sql(publish, {'b':'a','expected':0}).rowcount, 1)
        self.assertEqual(self.sql(publish, {'b':'b','expected':0}).rowcount, 0)
        self.sql("INSERT INTO blocks VALUES('item','002',4,NULL)")
        self.sql('UPDATE workspace SET generation=generation+1')
        self.assertEqual(self.sql(publish, {'b':'b','expected':2}).rowcount, 1)
        self.sql('UPDATE workspace SET active_id=previous_id,previous_id=NULL,generation=generation+1')
        visible = """SELECT a.item_id FROM workspace w JOIN items a ON a.build_id=w.active_id
          JOIN items c ON c.build_id=w.catalog_id AND a.item_id=c.item_id
          LEFT JOIN blocks b ON b.scope='item' AND b.entity_id=a.item_id
          WHERE a.is_active AND c.is_active AND b.entity_id IS NULL"""
        self.assertEqual(self.sql(visible).fetchall(), [])
        self.sql("DELETE FROM blocks WHERE scope='item' AND entity_id='002'")
        self.assertEqual(self.sql(visible).fetchall(), [('002',)])

    def test_delivery_migration_and_reconciliation(self):
        self.db.executescript((ROOT/'db/002_delivery.sql').read_text())
        self.assertEqual(self.sql('PRAGMA user_version').fetchone()[0],2)
        create = """INSERT INTO deliveries(delivery_id,actor,idem_key,request_hash,sink_id,
                  config_hash,build_id,generation,spec,status,created_us,updated_us)
                  VALUES (?,'ops',?,'h','hive','cfg','b',1,'{}','pending',1,1)"""
        self.sql(create,('d1','k1'))
        self.sql("UPDATE deliveries SET status='staging'")
        promote = """UPDATE deliveries SET status='committing',row_count=48,digest=?
                     WHERE delivery_id='d1' AND status='staging' AND EXISTS
                     (SELECT 1 FROM workspace WHERE enabled=1
                      AND active_id=deliveries.build_id AND generation=deliveries.generation)"""
        self.assertEqual(self.sql(promote,('f'*64,)).rowcount,0)
        self.sql("""INSERT INTO datasets(dataset_id,mode,spec,status,stage,progress,digest,
          report,observed_us,valid_until_us,created_us,actor,request_hash)
          VALUES ('ds','materialize','{}','ready','seal',100,'digest','{}',1,99,2,'admin','h')""")
        self.sql("""INSERT INTO builds(build_id,dataset_id,status,stage,progress,mapping,strategy,
          observed_us,valid_until_us,catalog_digest,sha256,report,created_us,actor,request_hash)
          VALUES ('b','ds','ready','save',100,'{}','{}',1,99,'d','h','{}',3,'admin','h')""")
        self.sql("UPDATE workspace SET enabled=1,active_id='b',catalog_id='b',generation=1")
        self.sql("SAVEPOINT race")
        self.sql("UPDATE workspace SET generation=generation+1")
        self.assertEqual(self.sql(promote,('f'*64,)).rowcount,0)
        self.sql("ROLLBACK TO race")
        self.sql("RELEASE race")
        self.assertEqual(self.sql(promote,('f'*64,)).rowcount,1)
        self.sql("UPDATE deliveries SET status='unknown'")
        with self.assertRaises(sqlite3.IntegrityError):
            self.sql(create,('d2','k2'))
        with self.assertRaises(sqlite3.IntegrityError):
            self.sql("UPDATE deliveries SET status='committed'")
        self.sql("UPDATE deliveries SET status='committed',receipt='r1'")
        with self.assertRaises(sqlite3.IntegrityError):
            self.sql(create,('d2','k1'))
        self.sql(create,('d2','k2'))

    def test_feedback(self):
        self.sql("""INSERT INTO decisions VALUES('rq_01','b_audio',1,'detail',1,99,'["B","C"]')""")
        insert = "INSERT INTO feedback VALUES(?,?,?,?,?,'s',?,?,?)"
        events = fixture('api/feedback.json')['events']
        for i, e in enumerate(events):
            self.sql(insert, (e['event_id'], 'rq_01', e['action'], e['item_id'], e['position'], 2+i, 5, 'd'))
        for key, item, pos in [('tap_b','C',2),('new','B',2),('new','C',1)]:
            with self.assertRaises(sqlite3.IntegrityError):
                self.sql(insert, (key,'rq_01','impression',item,pos,6,7,'d'))
        self.assertEqual(self.sql("SELECT count(*) FROM feedback WHERE action='impression'").fetchone()[0], 1)
        self.sql("DELETE FROM decisions WHERE expires_us<=99")
        self.assertEqual(self.sql('SELECT count(*) FROM feedback').fetchone()[0], 0)


if __name__ == '__main__':
    print('SQLite', sqlite3.sqlite_version)
    unittest.main(verbosity=2)
