"""Draw the HuiLiu mark at each Windows icon size, with no image dependency."""
from pathlib import Path
from math import hypot
import struct

def draw(x,y):
    if hypot(max(abs(x-20)-9,0),max(abs(y-20)-9,0))>10:
        return (0,0,0,0)
    bg=(29,87+int((40-y)*.55),205+int(x*.8),255)
    for color,pts in [
        ((255,255,255,255),[(8,12),(13,12),(24,28),(31,28)]),
        ((255,255,255,255),[(8,28),(13,28),(24,12),(31,12)]),
        ((98,253,214,255),[(28,17),(31,20),(28,23)])]:
        for (a,b),(c,d) in zip(pts,pts[1:]):
            t=max(0,min(1,((x-a)*(c-a)+(y-b)*(d-b))/((c-a)**2+(d-b)**2)))
            if hypot(x-a-t*(c-a),y-b-t*(d-b))<1.65:
                return color
    return bg

def bitmap(n):
    colors=bytearray()
    mask=bytearray(n*((n+31)//32)*4)
    for row in range(n):
        for x in range(n):
            s=[draw((x+(i+.5)/3)*40/n,(n-1-row+(j+.5)/3)*40/n) for i in range(3) for j in range(3)]
            points=[p for p in s if p[3]]
            if points:
                colors.extend(sum(p[c] for p in points)//len(points) for c in (2,1,0))
                colors.append(255*len(points)//9)
            else:
                colors.extend(bytes(4))
                mask[row*((n+31)//32)*4+x//8]|=128>>(x%8)
    return struct.pack('<IIIHHIIIIII',40,n,2*n,1,32,0,len(colors),0,0,0,0)+colors+mask

def write_icon(output):
    sizes=(16,20,24,32,40,48,64,128)
    header=struct.pack('<HHH',0,1,len(sizes))
    data=b''
    for n in sizes:
        bmp=bitmap(n)
        header+=struct.pack('<BBBBHHII',n,n,0,0,1,32,len(bmp),6+len(sizes)*16+len(data))
        data+=bmp
    output.parent.mkdir(parents=True,exist_ok=True)
    output.write_bytes(header+data)

if __name__=='__main__':
    write_icon(Path(__file__).resolve().parents[1]/'build/HuiLiu.ico')
