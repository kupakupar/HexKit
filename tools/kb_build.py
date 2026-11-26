"""kb_build.py — 组装机制知识库 kb.json(内嵌进 exe, augthink.go 用)

输入(都在 kb/ 目录):
  augments_src.json / champions_src.json  官方描述(由 Data Dragon / aramgg 整理)
  augments_ann.json / champions_ann.json  标注(Codex 初标, 词表固定)
  overrides.json                          人工修正(优先级最高)
输出: 项目根目录 kb.json

用法: python tools/kb_build.py
新版本出了新海克斯/新英雄: 补充 *_src.json → 让 Codex 按同一词表标注新增条目并合进 *_ann.json → 重跑本脚本。
"""
import json, os, sys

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


def load(name):
    with open(os.path.join(KB, name), encoding='utf-8') as f:
        return json.load(f)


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

    if errs:
        print('\n'.join(errs))
        sys.exit(1)
    kb = {'version': ov.get('version', '1'), 'patch': ov.get('patch', ''), 'augments': augs, 'champions': champs}
    with open(os.path.join(ROOT, 'kb.json'), 'w', encoding='utf-8') as f:
        json.dump(kb, f, ensure_ascii=False, separators=(',', ':'))
    print(f'kb.json: {len(augs)} 海克斯 / {len(champs)} 英雄')


if __name__ == '__main__':
    main()
