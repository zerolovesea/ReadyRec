"""离线模型计划的跨字段参考校验。先通过 api/model-plan.schema.json，再调用本函数。
capabilities 为测试中的已确认能力集合，不能从客户端读取。此处不训练模型。此文件仅供设计测试，生产由 Go 编译计划。
"""
from datetime import datetime
import json


def check_plan(plan, capabilities):
    def require(condition, error):
        if not condition:
            raise ValueError(error)

    def resolve(value, allowed):
        spec = {'name':value, 'version':1, 'params':{}} if isinstance(value, str) else value
        name = spec['name']
        require(name in allowed and spec['version'] == 1, 'MODEL_UNAVAILABLE')
        # 这里限定展示的可调参数。生产以通过校验的模型目录为准。
        if name in {'lightgbm','xgboost','custom_lr'}:
            require(name in capabilities, 'MODEL_UNAVAILABLE')
        if name.startswith('recbole_'):
            require('recbole' in capabilities and 'torch' in capabilities, 'MODEL_UNAVAILABLE')
        if name in {'two_tower','gru','sasrec','hier_gru','semantic_id','deepfm','din',
                    'shared_bottom','mmoe','ple'}:
            require('torch' in capabilities, 'MODEL_UNAVAILABLE')
        fields = {'two_tower':('dim', 64, 4, 128), 'mmoe':('experts', 4, 2, 8),
                  'custom_lr':('epochs',40,1,200), 'lightgbm':('num_leaves',31,2,255),
                  'xgboost':('max_depth',6,1,12)}
        params = dict(spec['params'])
        if name == 'item_cf':
            params.setdefault('unit','session')
            require(set(params)=={'unit'} and params['unit'] in ('session','subject'),
                    'INVALID_MODEL_PARAMS')
            require(params['unit']!='subject' or subject, 'HISTORY_REQUIRED')
        elif name in fields:
            k, default, lo, hi = fields[name]
            params.setdefault(k, default)
            require(set(params) == {k} and type(params[k]) is int and lo <= params[k] <= hi,
                    'INVALID_MODEL_PARAMS')
        else:
            require(not params, 'INVALID_MODEL_PARAMS')
        return name, json.dumps(params, sort_keys=True)

    a,b,c,w = (datetime.fromisoformat(plan['split'][k]) for k in
               ['train_end','valid_end','test_end','complete_through'])
    require(a < b < c <= w, 'INVALID_SPLIT')
    subject = plan['history']['scope'] == 'subject'
    batch = plan['delivery'] == 'batch'
    require(not subject or 'subject' in capabilities, 'HISTORY_REQUIRED')
    require(batch or 'online' in capabilities, 'DELIVERY_MISMATCH')
    used, groups = set(), {}
    recall = {'content','popular','transition_count','item_cf','bpr_mf','two_tower',
              'gru','sasrec','hier_gru','semantic_id','recbole_gru4rec',
              'recbole_sasrec','recbole_bert4rec'}
    single = {'lr','fm','lightgbm','xgboost','custom_lr','deepfm','din'}
    multi = {'shared_bottom','mmoe','ple'}
    for scene, cfg in plan['scenes'].items():
        routes = [resolve(ref, recall)[0] for ref in cfg['recall']]
        if 'recall_limits' in cfg:
            require(len(cfg['recall_limits']) == len(routes), 'INVALID_RECALL_LIMITS')
        if 'fallback_limit' in cfg:
            require(cfg['fallback'] != 'empty', 'INVALID_FALLBACK')
        if cfg.get('exclude_seen'):
            require('events' in capabilities, 'HISTORY_REQUIRED')
        if 'max_per_group' in cfg:
            require('group' in capabilities, 'MISSING_GROUP')
        require(len(set(routes)) == len(routes), 'DUPLICATE_RECALL')
        ranker, params = resolve(cfg['ranker'], single | multi | {'none'})
        if 'hier_gru' in routes:
            require(subject and plan['history']['max_sessions'] >= 2, 'HISTORY_REQUIRED')
        if 'bpr_mf' in routes:
            require(subject, 'HISTORY_REQUIRED')
        if batch and not subject:
            require(not (set(routes)-{'content','popular','transition_count','item_cf'})
                    and ranker != 'din', 'DELIVERY_MISMATCH')
        needs = {cfg['fallback']} | set(routes)
        if 'content' in needs:
            require('content' in capabilities, 'MISSING_FEATURE')
        if needs-{'content','empty'} or ranker == 'din':
            require('events' in capabilities, 'HISTORY_REQUIRED')
        if 'semantic_id' in routes:
            require(batch and 'semantic_vectors' in capabilities, 'SEMANTIC_INPUT_REQUIRED')
        if cfg.get('reranker') == 'llm_rerank':
            require(batch and 'local_llm' in capabilities and 'public_text' in capabilities,
                    'RERANK_UNAVAILABLE')
        u = cfg['utility']
        require(set(u) <= set(plan['tasks']) and u.get('dismiss',0) <= 0, 'INVALID_OBJECTIVE')
        require((ranker == 'none' and not u) or
                (any(u.values()) and ((ranker in single and len(u) == 1) or
                                      (ranker in multi and len(u) >= 2))), 'INVALID_OBJECTIVE')
        if ranker != 'none':
            require('mature_exposures' in capabilities, 'INSUFFICIENT_LABELS')
        used.update(u)
        if 'share_group' in cfg:
            require(ranker != 'none' and 'joint_training' in capabilities, 'SHARING_DENIED')
            key = cfg['share_group']
            signature = (ranker, params, tuple(sorted(u)))
            require(groups.setdefault(key, signature) == signature, 'INCOMPATIBLE_HEADS')
    require(used == set(plan['tasks']), 'INVALID_OBJECTIVE')


def check_installed(plan, capabilities, catalog):
    """Require explicit self-tested slot/name/version registrations in addition to runtime flags."""
    check_plan(plan, capabilities)
    for scene in plan['scenes'].values():
        for slot, entries in [('recall',scene['recall'] + [scene['fallback']]),
                              ('rank',[scene['ranker']]), ('rerank',[scene.get('reranker','none')])]:
            for entry in entries:
                name, version = (entry,1) if isinstance(entry,str) else (entry['name'],entry['version'])
                if name not in ('none','empty') and (slot,name,version) not in catalog:
                    raise ValueError('MODEL_UNAVAILABLE')
