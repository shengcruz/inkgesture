"""Build Windows amd64 and universal macOS from this directory. Python 3.10+, Go 1.25."""
import os, shutil, subprocess, struct, zipfile, plistlib, zlib, hashlib, sys
from pathlib import Path

root = Path(__file__).resolve().parent
os.chdir(root)
work, out = Path('.work'), Path('dist')
work.mkdir(exist_ok=True)
out.mkdir(exist_ok=True)
be=lambda n:struct.pack('>I',n)

def app_icon(n):
    def chunk(tag,b):
        return be(len(b))+tag+b+be(zlib.crc32(tag+b))
    def inside(x,y,a,b,c,d):
        dx,dy=c-a,d-b
        f=max(0,min(1,((x-a)*dx+(y-b)*dy)/(dx*dx+dy*dy)))
        return (x-a-f*dx)**2+(y-b-f*dy)**2<3.4
    rows=bytearray()
    for y in range(n):
        rows.append(0)
        for x in range(n):
            a,b=(x+.5)*40/n,(y+.5)*40/n
            if max(abs(a-20)-9,0)**2+max(abs(b-20)-9,0)**2>121:
                rows.extend((0,0,0,0))
            elif any(inside(a,b,*k) for k in [(10,12,10,28),(10,28,29,28),(21,20,29,12),(21,12,29,12),(29,12,29,20)]):
                rows.extend((206,250,118,255))
            else:
                rows.extend((0,107,98,255))
    return bytes.fromhex("89504e470d0a1a0a")+chunk(b'IHDR',be(n)*2+bytes([8,6,0,0,0]))+chunk(b'IDAT',zlib.compress(rows))+chunk(b'IEND',b'')

def binary(name):
    result=shutil.which(name) or next(work.glob('**/'+name+'.exe'),None)
    if not result: raise RuntimeError('Missing tool '+name)
    return str(Path(result).resolve())

def run(*args,**env):
    subprocess.run(list(map(str,args)),env=dict(os.environ,**env),check=True)

def build(osname,arch,dest):
    run('go','build','-trimpath','-buildvcs=false','-ldflags',
        '-s -w'+(' -H=windowsgui' if osname=='windows' else ''),'-o',dest,'.',
        GOOS=osname,GOARCH=arch,CGO_ENABLED='0')

def entry(z,name,data,executable=False):
    i=zipfile.ZipInfo(name)
    i.create_system=3
    i.external_attr=(0o100755 if executable else 0o100644)<<16
    z.writestr(i,data,compress_type=zipfile.ZIP_DEFLATED)

def set_version(win):
    """Embed Windows VERSIONINFO, preserving the application icon."""
    import ctypes as ct
    from ctypes import wintypes as wt
    ver=(1,1,6,0)
    def pad(value):
        return value+bytes(-len(value)%4)
    def wide(s):
        return (s+chr(0)).encode('utf-16-le')
    def node(k,v=b'',children=(),text=True):
        body=pad(bytes(6)+wide(k))+v
        for child in children: body=pad(body)+child
        return struct.pack('<HHH',len(body),len(v)//(2 if text else 1),int(text))+body[6:]
    num=lambda i: (ver[i]<<16)|ver[i+1]
    fixed=struct.pack('<13I',0xfeef04bd,0x10000,num(0),num(2),num(0),num(2),63,0,0x40004,1,0,0,0)
    version='.'.join(map(str,ver))
    fields=dict(FileDescription='InkGesture',ProductName='InkGesture',FileVersion=version,
                ProductVersion=version,InternalName='InkGesture',OriginalFilename='InkGesture.exe')
    table=node('040904B0',children=[node(k,wide(v)) for k,v in fields.items()])
    data=node('VS_VERSION_INFO',fixed,[
        node('StringFileInfo',children=[table]),
        node('VarFileInfo',children=[node('Translation',struct.pack('<HH',1033,1200),text=False)])],False)
    api=ct.WinDLL('kernel32',use_last_error=True)
    start,update,end=api.BeginUpdateResourceW,api.UpdateResourceW,api.EndUpdateResourceW
    start.argtypes=[wt.LPCWSTR,wt.BOOL]
    start.restype=wt.HANDLE
    update.argtypes=[wt.HANDLE,ct.c_void_p,ct.c_void_p,wt.WORD,ct.c_void_p,wt.DWORD]
    end.argtypes=[wt.HANDLE,wt.BOOL]
    h=start(str(win.resolve()),False)
    if not h: raise ct.WinError(ct.get_last_error())
    if not update(h,16,1,1033,data,len(data)):
        error=ct.get_last_error()
        end(h,True)
        raise ct.WinError(error)
    if not end(h,False): raise ct.WinError(ct.get_last_error())

def pack():
    icons={s:app_icon(s) for s in (16,32,64,128,256,512)}
    head,pixels=bytearray(struct.pack('<HHH',0,1,5)),bytearray()
    for s,b in list(icons.items())[:5]:
        head.extend(struct.pack('<BBBBHHII',s%256,s%256,0,0,1,32,len(b),86+len(pixels)))
        pixels.extend(b)
    (work/'InkGesture.ico').write_bytes(head+pixels)
    win=out/'InkGesture.exe'
    if '--mac-only' not in sys.argv:
        run(binary('rsrc'),'-arch','amd64','-ico',work/'InkGesture.ico','-o','ink_windows_amd64.syso')
        import tempfile
        with tempfile.TemporaryDirectory(dir=work) as tmp:
            staged=Path(tmp)/'InkGesture.exe'
            build('windows','amd64',staged)
            if os.name=='nt':set_version(staged)
            os.replace(staged, win)
    if '--windows-only' in sys.argv:
        return package_source(win,out/'InkGesture-macOS-Universal.zip')
    rc=binary('rcodesign')
    app=work/'InkGesture.app'
    contents=app/'Contents'
    exe=contents/'MacOS'/'InkGesture'
    exe.parent.mkdir(parents=True,exist_ok=True)
    resources=contents/'Resources'
    resources.mkdir(exist_ok=True)
    data=b''.join(tag+be(len(b)+8)+b for tag,b in zip((b'icp4',b'icp5',b'icp6',b'ic07',b'ic08',b'ic09'),icons.values()))
    (resources/'InkGesture.icns').write_bytes(b'icns'+be(len(data)+8)+data)
    info=dict(CFBundleIdentifier="local.inkgesture.desktop",CFBundleName="InkGesture",
        CFBundleDisplayName="划迹",CFBundleExecutable="InkGesture",CFBundleIconFile="InkGesture",
        CFBundlePackageType="APPL",CFBundleInfoDictionaryVersion="6.0",CFBundleShortVersionString="1.1.4",
        CFBundleVersion="3",LSMinimumSystemVersion="12.0",LSUIElement=True,NSHighResolutionCapable=True,
        NSInputMonitoringUsageDescription="划迹使用鼠标按键和移动事件识别手势。")
    (contents/'Info.plist').write_bytes(plistlib.dumps(info))
    for cpu in ['amd64','arm64']:build('darwin',cpu,work/cpu)
    run(rc,'macho-universal-create','--output',exe,work/'amd64',work/'arm64')
    run(rc,'sign',app)
    fat=exe.read_bytes()
    assert fat[:8]==bytes.fromhex('cafebabe00000002')
    for i,cpu in enumerate([0x1000007,0x100000c]):
        cp,sub,offset,size,align=struct.unpack_from('>5I',fat,8+20*i)
        assert cp==cpu and offset%(1<<align)==0 and offset+size<=len(fat)
        assert fat[offset:offset+4]==bytes.fromhex('cffaedfe')
        assert b'local.inkgesture.desktop' in fat[offset:offset+size]
    mac=out/'InkGesture-macOS-Universal.zip'
    with zipfile.ZipFile(mac,'w') as z:
        for f in app.rglob('*'):
            if f.is_file():entry(z,f.relative_to(work).as_posix(),f.read_bytes(),f==exe)
        for f in ('README.md','THIRD_PARTY.txt'):entry(z,f,Path(f).read_bytes())
    with zipfile.ZipFile(mac) as z:
        assert z.testzip()==None
        assert z.getinfo('InkGesture.app/Contents/MacOS/InkGesture').external_attr>>16==0o100755
        assert 'InkGesture.app/Contents/_CodeSignature/CodeResources' in z.namelist()
    package_source(win,mac)

def package_source(win,mac):
    src=out/'InkGesture-source.zip'
    with zipfile.ZipFile(src,'w') as z:
        for f in [*Path('.').glob('*.go'),*map(Path,['go.mod','go.sum','index.html','build.py','verify.py','README.md','THIRD_PARTY.txt','REA.md','.gitignore'])]:
            entry(z,f.name,f.read_bytes())
    for name in ['README.md','THIRD_PARTY.txt']:shutil.copyfile(name,out/name)
    (out/'SHA256.txt').write_text(''.join(hashlib.sha256(f.read_bytes()).hexdigest()+'  '+f.name+'\n' for f in (win,mac,src)),encoding='ascii')

if __name__=='__main__':
    pack()
    run(sys.executable,'verify.py')

