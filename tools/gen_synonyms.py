#!/usr/bin/env python3
"""从《同义词词林扩展版》（哈工大信息检索研究室）生成 internal/synonym/cilin.txt：搜索时自动带上的同义词。
用法: python3 tools/gen_synonyms.py [cilin.txt]   不给文件时从 github.com/bububa/cilin 下载（固定版本）

词林每行一组：编码 + 词。编码末位「=」是同义词组，「#」是相关词（不同义），「@」是只有一个词的组。
全文搜索里扩展错一个词就是满屏误命中，所以只取一部分：
- 只用「=」组；不用 K（助语）、L（敬语）两大类（虚词、客套话）；
- 只留 2～4 个汉字的词：单字（如 店、号、文）一扩展几乎每个文件都命中；
- 过滤后超过 10 个词的大组整组不用（大组多是泛泛的一类东西，不是同义词）。
"""
import sys
import urllib.request

SRC = 'https://raw.githubusercontent.com/bububa/cilin/0e56a2d331f6a9832a4ceb1b6f9135a9a0155273/cilin.txt'
OUT = 'internal/synonym/cilin.txt'
MAX_GROUP = 10


def cjk(w):
    return all('一' <= c <= '鿿' for c in w)


def main():
    if len(sys.argv) > 1:
        text = open(sys.argv[1], encoding='utf-8').read()
    else:
        text = urllib.request.urlopen(SRC).read().decode('utf-8')
    groups, seen = [], set()
    for line in text.splitlines():
        p = line.split()
        if len(p) < 3 or not p[0].endswith('=') or p[0][0] in 'KL':
            continue
        ws = []
        for w in p[1:]:
            if 2 <= len(w) <= 4 and cjk(w) and w not in ws:
                ws.append(w)
        if 2 <= len(ws) <= MAX_GROUP:
            key = ' '.join(sorted(ws))
            if key not in seen:
                seen.add(key)
                groups.append(ws)
    with open(OUT, 'w', encoding='utf-8', newline='\n') as f:
        f.write('# 由 tools/gen_synonyms.py 生成，不要手改。数据来自哈工大信息检索研究室《同义词词林扩展版》。\n')
        f.write('# 每行一组同义词。\n')
        for ws in groups:
            f.write(' '.join(ws) + '\n')
    words = {w for ws in groups for w in ws}
    print(f'{len(groups)} 组，{len(words)} 个词')


main()
