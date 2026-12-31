"""Build Windows amd64 and universal macOS from this directory. Python 3.10+, Go 1.25."""
import argparse, os, shutil, subprocess, struct, zipfile, plistlib, zlib, hashlib, sys, tempfile
from pathlib import Path

root = Path(__file__).resolve().parent
work, out = root/'.work', root/'dist'
VERSION = '1.2.0'
WIN_EXE = 'InkGesture.exe'
WIN_ZIP = f'InkGesture-{VERSION}-Windows-x64.zip'
MAC_ZIP = 'InkGesture-macOS-Universal.zip'
SRC_ZIP = 'InkGesture-source.zip'
DOCUMENTS = ('LICENSE', 'README.md', 'THIRD_PARTY.txt')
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
    result=shutil.which(name) or next(work.glob('**/'+name+('.exe' if os.name=='nt' else '')),None)
    if not result: raise RuntimeError('Missing tool '+name)
    return str(Path(result).resolve())

def run(*args,**env):
    subprocess.run(list(map(str,args)),cwd=root,env=dict(os.environ,**env),check=True)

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
    ver=(*map(int,VERSION.split('.')),0)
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

def add_documents(z):
    for name in DOCUMENTS:
        entry(z, name, (root/name).read_bytes())

def source_files():
    # Only ship tracked source inputs. Personal REA notes and local ignore files
    # are not present in the public repository and are not build dependencies.
    yield from sorted(root.glob('*.go'))
    for name in ('go.mod','go.sum','index.html','build.py','verify.py',*DOCUMENTS):
        yield root/name
    form = root/'.github/ISSUE_TEMPLATE/feedback.yml'
    if form.is_file():
        yield form

def pack_windows(stage, icons):
    head,pixels=bytearray(struct.pack('<HHH',0,1,5)),bytearray()
    for s,b in list(icons.items())[:5]:
        head.extend(struct.pack('<BBBBHHII',s%256,s%256,0,0,1,32,len(b),86+len(pixels)))
        pixels.extend(b)
    icon=stage/'InkGesture.ico'
    icon.write_bytes(head+pixels)
    run(binary('rsrc'),'-arch','amd64','-ico',icon,'-o',root/'ink_windows_amd64.syso')
    win=stage/WIN_EXE
    build('windows','amd64',win)
    if os.name=='nt':
        set_version(win)
    with zipfile.ZipFile(stage/WIN_ZIP,'w') as z:
        entry(z,WIN_EXE,win.read_bytes(),True)
        add_documents(z)

def pack_mac(stage, icons):
    rc=binary('rcodesign')
    app=stage/'InkGesture.app'
    contents=app/'Contents'
    exe=contents/'MacOS'/'InkGesture'
    exe.parent.mkdir(parents=True,exist_ok=True)
    resources=contents/'Resources'
    resources.mkdir(exist_ok=True)
    data=b''.join(tag+be(len(b)+8)+b for tag,b in zip((b'icp4',b'icp5',b'icp6',b'ic07',b'ic08',b'ic09'),icons.values()))
    (resources/'InkGesture.icns').write_bytes(b'icns'+be(len(data)+8)+data)
    info=dict(CFBundleIdentifier="local.inkgesture.desktop",CFBundleName="InkGesture",
        CFBundleDisplayName="划迹",CFBundleExecutable="InkGesture",CFBundleIconFile="InkGesture",
        CFBundlePackageType="APPL",CFBundleInfoDictionaryVersion="6.0",CFBundleShortVersionString=VERSION,
        CFBundleVersion="4",LSMinimumSystemVersion="12.0",LSUIElement=True,NSHighResolutionCapable=True,
        NSInputMonitoringUsageDescription="划迹使用鼠标按键和移动事件识别手势。")
    (contents/'Info.plist').write_bytes(plistlib.dumps(info))
    for cpu in ['amd64','arm64']:build('darwin',cpu,stage/cpu)
    run(rc,'macho-universal-create','--output',exe,stage/'amd64',stage/'arm64')
    run(rc,'sign',app)
    with zipfile.ZipFile(stage/MAC_ZIP,'w') as z:
        for f in sorted(app.rglob('*')):
            if f.is_file():
                entry(z,f.relative_to(stage).as_posix(),f.read_bytes(),f==exe)
        add_documents(z)

def pack():
    parser=argparse.ArgumentParser(description=__doc__)
    mode=parser.add_mutually_exclusive_group()
    mode.add_argument('--mac-only',action='store_true')
    mode.add_argument('--windows-only',action='store_true')
    args=parser.parse_args()
    work.mkdir(exist_ok=True)
    out.mkdir(exist_ok=True)
    icons={s:app_icon(s) for s in (16,32,64,128,256,512)}
    # Never reuse a previous app bundle or list stale binaries in the manifest.
    with tempfile.TemporaryDirectory(prefix='ink-build-',dir=work) as tmp:
        stage=Path(tmp)
        names=[]
        if not args.mac_only:
            pack_windows(stage,icons)
            names.extend([WIN_EXE,WIN_ZIP])
        if not args.windows_only:
            pack_mac(stage,icons)
            names.append(MAC_ZIP)
        with zipfile.ZipFile(stage/SRC_ZIP,'w') as z:
            for f in source_files():
                entry(z,f.relative_to(root).as_posix(),f.read_bytes())
        names.append(SRC_ZIP)
        for name in DOCUMENTS:
            shutil.copyfile(root/name,stage/name)
        (stage/'SHA256.txt').write_text(''.join(
            hashlib.sha256((stage/name).read_bytes()).hexdigest()+'  '+name+'\n'
            for name in names),encoding='ascii',newline='\n')
        run(sys.executable,'-B',root/'verify.py','--directory',stage,*sys.argv[1:])
        for name in (*names,*DOCUMENTS,'SHA256.txt'):
            os.replace(stage/name,out/name)
        print(f'InkGesture {VERSION} packaged in {out}')

if __name__=='__main__':
    pack()

