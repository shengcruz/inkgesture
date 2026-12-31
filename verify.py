"""Verify ZIP metadata and ad hoc code directory hashes, independent of the signing tool.
Does not verify identity, notarization, Gatekeeper or the dynamic behavior on macOS.
"""
from pathlib import Path
from hashlib import sha256
from struct import unpack_from
import plistlib
import zipfile
import argparse
import os
from build import DOCUMENTS, MAC_ZIP, SRC_ZIP, VERSION, WIN_EXE, WIN_ZIP, root, source_files

def check_macho(m, info, resources):
    pos = 32
    for _ in range(unpack_from('<I',m,16)[0]):
        kind, length = unpack_from('<II',m,pos)
        if kind == 0x1d:
            offset, size = unpack_from('<II',m,pos+8)
            sig = m[offset:offset+size]
            break
        pos += length
    else:
        raise ValueError('no code signature')
    magic,length,count = unpack_from('>3I',sig)
    assert magic == 0xfade0cc0 and length<=len(sig)
    blobs = {}
    for i in range(count):
        id,start = unpack_from('>2I',sig,12+i*8)
        blobs[id] = sig[start:start+unpack_from('>I',sig,start+4)[0]]
    cd = blobs[0]
    magic,length,version,flags,hpos,ipos,special,n,limit,width,method,platform,shift = unpack_from('>9I4B',cd)
    assert magic==0xfade0c02 and flags&2 and method==2 and width==32
    assert cd[ipos:].split(b'\0',1)[0] == b'local.inkgesture.desktop'
    assert limit==offset and n==(limit+(1<<shift)-1)>>shift
    assert special>=3
    for j,data in enumerate([info,blobs[2],resources],1):
        assert sha256(data).digest()==cd[hpos-j*32:hpos-(j-1)*32], ('slot',j)
    for j in range(n):
        page = m[j<<shift:min((j+1)<<shift,limit)]
        assert sha256(page).digest()==cd[hpos+32*j:hpos+32*j+32], ('page',j)
    return n

def check_archive(z, expected):
    assert sorted(z.namelist()) == sorted(expected), ('unexpected ZIP contents', z.filename, z.namelist())
    assert z.testzip() is None, ('corrupt ZIP', z.filename)
    for doc in DOCUMENTS:
        assert z.read(doc) == (root/doc).read_bytes(), ('document mismatch', z.filename, doc)

def check_windows(out):
    pe = (out/WIN_EXE).read_bytes()
    head = unpack_from('<I',pe,60)[0]
    assert pe[:2] == b'MZ' and pe[head:head+6] == b'PE\0\0\x64\x86', 'expected AMD64 PE'
    assert unpack_from('<H',pe,head+24+68)[0] == 2, 'expected Windows GUI application'
    if os.name == 'nt':
        start = pe.find('VS_VERSION_INFO\0'.encode('utf-16-le'))
        assert start >= 0, 'missing Windows version resource'
        ver = (*map(int,VERSION.split('.')), 0)
        hi, lo = ver[0]<<16 | ver[1], ver[2]<<16 | ver[3]
        fixed = pe.find(bytes.fromhex('bd04effe'), start, start+64)
        assert fixed >= 0 and unpack_from('<4I',pe,fixed+8) == (hi,lo,hi,lo), 'Windows version mismatch'
    with zipfile.ZipFile(out/WIN_ZIP) as z:
        check_archive(z, [WIN_EXE,*DOCUMENTS])
        assert z.read(WIN_EXE) == pe, 'Windows ZIP contains a different executable'
    print(f'{WIN_ZIP}: x64 GUI, matching executable, README and licenses OK')

def check_mac(z):
    base = 'InkGesture.app/Contents/'
    check_archive(z,[base+path for path in ('Info.plist','Resources/InkGesture.icns',
                   'MacOS/InkGesture','_CodeSignature/CodeResources')]+list(DOCUMENTS))
    info = z.read(base+'Info.plist')
    meta = plistlib.loads(info)
    assert meta['CFBundleShortVersionString'] == VERSION, 'macOS version mismatch'
    assert meta['CFBundleIdentifier'] == 'local.inkgesture.desktop'
    exe = base+'MacOS/'+meta['CFBundleExecutable']
    assert z.getinfo(exe).external_attr>>16==0o100755
    rules = z.read(base+'_CodeSignature/CodeResources')
    resources = plistlib.loads(rules)['files2']
    assert 'Resources/InkGesture.icns' in resources, 'unsigned application icon'
    for name,record in resources.items():
        assert sha256(z.read(base+name)).digest()==record['hash2']
    fat = z.read(exe)
    assert fat[:8]==bytes.fromhex('cafebabe00000002')
    for i,cpu in enumerate([0x1000007,0x100000c]):
        cp,sub,offset,size,align=unpack_from('>5I',fat,8+20*i)
        assert cp==cpu and offset%(1<<align)==0 and offset+size<=len(fat)
        m = fat[offset:offset+size]
        assert unpack_from('<II',m)==(0xfeedfacf,cpu)
        print(['Intel','Apple Silicon'][i],check_macho(m,info,rules),'page hashes and 3 special slots OK')
    print(f'{MAC_ZIP}: version {VERSION}, executable mode, resources, ad hoc signatures and licenses OK')

def verify():
    if not __debug__:
        raise RuntimeError('Verification requires Python assertions. Disable -O and PYTHONOPTIMIZE.')
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--directory', type=Path, default=root/'dist')
    mode=parser.add_mutually_exclusive_group()
    mode.add_argument('--mac-only',action='store_true')
    mode.add_argument('--windows-only',action='store_true')
    args=parser.parse_args()
    out=args.directory.resolve()
    expected=[SRC_ZIP]
    if not args.mac_only:
        expected.extend([WIN_EXE,WIN_ZIP])
    if not args.windows_only:
        expected.append(MAC_ZIP)
    entries=[line.split() for line in (out/'SHA256.txt').read_text(encoding='ascii').splitlines()]
    assert sorted(name for digest,name in entries)==sorted(expected),'unexpected SHA256.txt entries'
    for digest,name in entries:
        assert sha256((out/name).read_bytes()).hexdigest()==digest, ('checksum mismatch',name)
    if not args.mac_only:
        check_windows(out)
    if not args.windows_only:
        with zipfile.ZipFile(out/MAC_ZIP) as z:
            check_mac(z)
    with zipfile.ZipFile(out/SRC_ZIP) as z:
        files = {f.relative_to(root).as_posix(): f for f in source_files()}
        check_archive(z,files)
        for name,path in files.items():
            assert z.read(name)==path.read_bytes(), ('source mismatch',name)
    print(f'{SRC_ZIP}: {len(files)} source and license files OK')
    print(f'InkGesture {VERSION}: all {len(entries)} SHA-256 checksums OK')

if __name__=='__main__':
    verify()

