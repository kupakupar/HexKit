"""kb_build.py — 组装机制知识库 kb.json(内嵌进 exe, augthink.go 用)

输入(都在 kb/ 目录):
  augments_src.json / champions_src.json  官方描述(由 Data Dragon / aramgg 整理)
  augments_ann.json / champions_ann.json  标注(Codex 初标, 词表固定)
  overrides.json                          人工修正(优先级最高)
输出: 项目根目录 kb.json

用法: python tools/kb_build.py
新版本出了新海克斯/新英雄: 补充 *_src.json → 让 Codex 按同一词表标注新增条目并合进 *_ann.json → 重跑本脚本。
"""
import json, os, re, sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
KB = os.path.join(ROOT, 'kb')

NEEDS = {'attacks', 'abilities', 'ult', 'crit', 'shield_giver', 'heal_giver', 'ally_buffs', 'dash', 'melee', 'ranged',
         'mana', 'takes_damage', 'low_hp', 'summoner', 'cc', 'kills', 'stacking'}
GIVES = set(('ap ad adaptive attack_speed crit haste hp armor mr tenacity move_speed shield heal lifesteal omnivamp '
             'true_dmg pct_hp_dmg burst sustained_dmg aoe cc execute gold item_upgrade mobility stealth revive grievous '
             'cleanse range size summoner_cd random_stats').split())
GOODVS = set('tanks squishies healers ap_heavy ad_heavy cc_heavy poke divers ranged melee shields'.split())
TEAM = set('frontline peel engage sustain damage anti_tank'.split())
HAS = set(('self_shield ally_shield self_heal ally_heal dash blink hard_cc soft_cc aoe stealth pct_hp_dmg true_dmg execute '
           'poke burst sustained_dmg engage peel frontline stacking summon transform').split())
ROLES = set('tank fighter mage marksman assassin enchanter catcher'.split())

_ICON_RE = re.compile(r'%i:[A-Za-z]+%')
_TAG_RE = re.compile(r'<[^>]+>')
_WS_RE = re.compile(r'\s+')


def _norm_desc(s):
    s = (s or '').replace('<br>', ' ')
    s = _ICON_RE.sub('', s)
    s = _TAG_RE.sub(' ', s)
    return _WS_RE.sub('', s).strip()


def load(name):
    with open(os.path.join(KB, name), encoding='utf-8') as f:
        return json.load(f)


def check_reco_db(augs, champs, aug_src, errs):
    """对照 reco_db.json 校验 Catalog 覆盖、失效 item: 引用与描述漂移告警"""
    db_path = os.path.join(ROOT, 'reco_db.json')
    if not os.path.exists(db_path):
        return []
    with open(db_path, encoding='utf-8') as f:
        db = json.load(f)
    warns = []
    db_augs = db.get('augments') or {}
    db_champs = db.get('champions') or {}
    catalog = db.get('catalog') or []
    cur_minor = '.'.join((db.get('ddragon') or '').split('.')[:2])

    # 1) 权威 Catalog 覆盖校验(缺失直接阻断)
    for aid in catalog:
        if aid not in augs:
            nm = (db_augs.get(aid) or {}).get('name', '?')
            errs.append(f'reco_db Catalog 海克斯 {aid} {nm} 在 kb 中缺失')
    for cid, ch in db_champs.items():
        if cid not in champs:
            errs.append(f'reco_db 英雄 {cid} {ch.get("name", "?")} 在 kb 中缺失')

    # 2) item: 前提必须是 reco_db.json 中的可购成装(排除小件、已删旧装与不可买任务奖励)
    buyable_finals = set()
    for iid, it in (db.get('items') or {}).items():
        if not isinstance(it, dict) or not it.get('final'):
            continue
        if not it.get('from') and len(iid) >= 6 and (iid.startswith('22') or iid.startswith('99')):
            continue
        buyable_finals.add(it.get('name', ''))
    if buyable_finals:
        for aid, a in augs.items():
            for n in a['needs']:
                if n.startswith('item:') and n[5:] not in buyable_finals:
                    errs.append(f'海克斯 {aid} {aug_src[aid]["name"]} 前提装备不是可购成装: {n}')

    # 3) 描述漂移告警(不阻断, 提示人工核查是否发生机制重做)
    drift = []
    for aid in catalog:
        da = db_augs.get(aid)
        src = aug_src.get(aid)
        if not da or not src:
            continue
        if da.get('changed') == cur_minor and cur_minor:
            drift.append(f'{aid} {da.get("name", "")}(changed={cur_minor})')
        elif da.get('desc') and src.get('desc'):
            n_db = _norm_desc(da['desc'])
            n_src = _norm_desc(src['desc'])
            # reco_db.json 的 desc 截断到 140 字符
            if n_db.endswith('…'):
                if not n_src.startswith(n_db[:-1]):
                    drift.append(f'{aid} {da.get("name", "")}(desc漂移)')
            elif n_db != n_src:
                drift.append(f'{aid} {da.get("name", "")}(desc漂移)')
    if drift:
        warns.append(f'[warn] 描述相对 reco_db.json 有变化({len(drift)} 张): ' + ', '.join(drift[:12]) + (' …' if len(drift) > 12 else ''))
    return warns


def main():
    aug_src = {r['id']: r for r in load('augments_src.json')}
    ch_src = {r['id']: r for r in load('champions_src.json')}
    aug_ann = load('augments_ann.json')
    ch_ann = load('champions_ann.json')
    ov = load('overrides.json') if os.path.exists(os.path.join(KB, 'overrides.json')) else {}
    item_names = set(load('item_names.json'))
    errs = []

    # 按机制从 gives 推出的克制/补短板(标注没写时补上; 来源记在 derived 里, 便于核对)
    DERIVE_VS = {'pct_hp_dmg': 'tanks', 'true_dmg': 'tanks', 'grievous': 'healers', 'mr': 'ap_heavy', 'armor': 'ad_heavy',
                 'tenacity': 'cc_heavy', 'cleanse': 'cc_heavy', 'burst': 'squishies', 'cc': 'divers', 'heal': 'poke'}
    DERIVE_TEAM = {'pct_hp_dmg': 'anti_tank', 'true_dmg': 'anti_tank'}
    augs = {}
    for aid, src in aug_src.items():
        a = dict(aug_ann.get(aid) or {})
        a.update((ov.get('augments') or {}).get(aid, {}))
        if not a:
            errs.append(f'海克斯 {aid} {src["name"]} 没有标注')
            continue
        out = {'needs': [], 'gives': [], 'good_vs': [], 'team_adds': [], 'timing': a.get('timing', 'any'),
               'champ_specific': a.get('champ_specific', ''), 'note': a.get('note', ''), 'confidence': a.get('confidence', 'low')}
        for n in a.get('needs', []):
            if n.startswith('item:'):
                if n[5:] in item_names:
                    out['needs'].append(n)
                else:
                    errs.append(f'海克斯 {src["name"]} 前提装备不存在: {n}')
            elif n in NEEDS:
                out['needs'].append(n)
            else:
                errs.append(f'海克斯 {src["name"]} needs 越界: {n}')
        for k, vocab in (('gives', GIVES), ('good_vs', GOODVS), ('team_adds', TEAM)):
            for g in a.get(k, []):
                (out[k].append(g) if g in vocab else errs.append(f'海克斯 {src["name"]} {k} 越界: {g}'))
        out['derived'] = []
        for g in out['gives']:
            for k, table in (('good_vs', DERIVE_VS), ('team_adds', DERIVE_TEAM)):
                t = table.get(g)
                if t and t not in out[k]:
                    out[k].append(t)
                    out['derived'].append(f'{k}:{t}<-{g}')
        if out['timing'] not in ('early', 'any', 'late'):
            errs.append(f'海克斯 {src["name"]} timing 越界: {out["timing"]}')
        augs[aid] = out

    champs = {}
    for cid, src in ch_src.items():
        a = dict(ch_ann.get(cid) or {})
        a.update((ov.get('champions') or {}).get(cid, {}))
        if not a:
            errs.append(f'英雄 {cid} {src["name"]} 没有标注')
            continue
        out = {'attacks': int(a.get('attacks', 1)), 'abilities': int(a.get('abilities', 1)), 'has': [], 'roles': [],
               'note': a.get('note', ''), 'confidence': a.get('confidence', 'low'),
               # 能直接算的不靠标注
               'ranged': src['range'] >= 325, 'mana': src.get('partype') == '法力',
               'spells': [src['passive']['name']] + [s['name'] for s in src['spells']]}
        for k, vocab in (('has', HAS), ('roles', ROLES)):
            for g in a.get(k, []):
                (out[k].append(g) if g in vocab else errs.append(f'英雄 {src["name"]} {k} 越界: {g}'))
        for k in ('ranged', 'mana'):  # 能算出来的字段也允许人工覆盖(如凯尔 6 级后变远程)
            v = (ov.get('champions') or {}).get(cid, {}).get(k)
            if isinstance(v, bool):
                out[k] = v
        if not (0 <= out['attacks'] <= 2 and 0 <= out['abilities'] <= 2):
            errs.append(f'英雄 {src["name"]} attacks/abilities 越界')
        champs[cid] = out

    warns = check_reco_db(augs, champs, aug_src, errs)

    if errs:
        print('\n'.join(errs))
        sys.exit(1)
    for w in warns:
        print(w)
    kb = {'version': ov.get('version', '1'), 'patch': ov.get('patch', ''), 'augments': augs, 'champions': champs}
    with open(os.path.join(ROOT, 'kb.json'), 'w', encoding='utf-8', newline='\n') as f:
        json.dump(kb, f, ensure_ascii=False, separators=(',', ':'))
    print(f'kb.json: {len(augs)} 海克斯 / {len(champs)} 英雄')


if __name__ == '__main__':
    main()
