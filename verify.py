"""Verify ZIP metadata and ad hoc code directory hashes, independent of the signing tool.
Does not verify identity, notarization, Gatekeeper or the dynamic behavior on macOS.
"""
from pathlib import Path
from hashlib import sha256
from struct import unpack_from
import plistlib
import zipfile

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

out = Path(__file__).resolve().parent/'dist'
for line in (out/'SHA256.txt').read_text().splitlines():
    digest, name = line.split()
    assert sha256((out/name).read_bytes()).hexdigest()==digest
pe = (out/'InkGesture.exe').read_bytes()
head = unpack_from('<I',pe,60)[0]
assert pe[head:head+6] == b'PE\0\0\x64\x86' and unpack_from('<H',pe,head+24+68)[0]==2
print('Windows x64 GUI OK')
with zipfile.ZipFile(out/'InkGesture-macOS-Universal.zip') as z:
    assert z.testzip() is None
    base = 'InkGesture.app/Contents/'
    info = z.read(base+'Info.plist')
    exe = base+'MacOS/'+plistlib.loads(info)['CFBundleExecutable']
    assert z.getinfo(exe).external_attr>>16==0o100755
    rules = z.read(base+'_CodeSignature/CodeResources')
    for name,meta in plistlib.loads(rules)['files2'].items():
        assert sha256(z.read(base+name)).digest()==meta['hash2']
    fat = z.read(exe)
    assert fat[:8]==bytes.fromhex('cafebabe00000002')
    for i,cpu in enumerate([0x1000007,0x100000c]):
        cp,sub,offset,size,align=unpack_from('>5I',fat,8+20*i)
        assert cp==cpu and offset%(1<<align)==0 and offset+size<=len(fat)
        m = fat[offset:offset+size]
        assert unpack_from('<II',m)==(0xfeedfacf,cpu)
        print(['Intel','Apple Silicon'][i],check_macho(m,info,rules),'page hashes and 3 special slots OK')
with zipfile.ZipFile(out/'InkGesture-source.zip') as z:
    assert z.testzip() is None
    for name in z.namelist():
        assert z.read(name)==(out.parent/name).read_bytes(), name
print('Source and checksums OK')

