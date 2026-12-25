# A kiszolgáló gondozása

[In English](server-care.md)

Olyan linuxos kiszolgálóhoz, amelyen a telepítő állította be a szolgáltatást. Az internetről való telepítés az
[install-script.md](install-script.md#one-command) oldalon olvasható (angolul). A telepítő a `yt2aorg-server` parancsot hagyja a
kiszolgálón. Ehhez rendszergazdai jog kell, ezért írjon elé `sudo`-t, ha nem rootként jelentkezik be.

| Mit szeretne? | Parancs |
|---|---|
| megnézni, mi fut, és mi van csak ezen a gépen | `sudo yt2aorg-server --remove-everything --dry-run` (semmit sem töröl) |
| [naplót küldeni a fejlesztőknek](#napló-a-fejlesztőknek) | `sudo yt2aorg-server --logs` |
| frissítés után [visszatérni](#visszatérés-az-előző-verzióhoz) | `sudo yt2aorg-server --rollback` |
| eltávolítani a programot, de megtartani az adatokat | a telepítés végén kiírt `Remove:` sor |
| [mindent törölni](#minden-törlése) | `sudo yt2aorg-server --remove-everything` |

A telepítő üzenetei angolul jelennek meg.

## Telepítés mappából

A **kiszolgálócsomag** egy mappa, benne a program, az ellenőrző összege és a `get.sh` szkript. Közzétett kiadás nélkül telepít,
és a kiszolgálón semmit sem kell fordítani. A saját gépén, a forráskód mappájában:

```bash
make server-bundle SERVER_BUNDLE="$HOME/yt2aorg-bundle"
```

Másolja a mappát a kiszolgálóra, és indítsa el benne a szkriptet. A cím helyére azt írja, amivel be szokott jelentkezni:

```bash
scp -r "$HOME/yt2aorg-bundle" root@203.0.113.10:yt2aorg-bundle
ssh -t root@203.0.113.10 sh yt2aorg-bundle/get.sh
```

Rootként ez a szkript a `--service` kapcsoló nélkül is a szolgáltatást telepíti. Az ffmpeghez, a yt-dlp-hez és a Denóhoz
internet kell. Az ellenőrző összeg a sérült másolatot szűri ki. Azt nem igazolja, hogy ki készítette a csomagot.

A telepítés:

- létrehozza a `yt2aorg` rendszerfelhasználót, amely nem tud bejelentkezni, és a zárt `/var/lib/yt2aorg` mappáját
- kevés joggal futó systemd-szolgáltatást telepít, amely a géppel együtt indul
- olyan `config.yaml` fájlt ír, amely egy oldal két videója között 3–6 perc szünetet tart, mert a YouTube a bérelt
  kiszolgálóktól gyakran kér robotellenőrzést, ha gyorsabbak. A már működő kiszolgáló beállításai nem változnak
- bekéri az archive.org-kulcsokat és a Telegram-botot. Amit beír, az nem jelenik meg, és nem kerül parancsba,
  előzményekbe vagy naplóba. Hagyja üresen, ha később adja meg: a kiszolgáló elindul, és vár a kulcsokra
- beállítja, hogy a `needrestart`, amely minden Ubuntu-kiszolgálón ott van, a rendszer frissítésekor ne indítsa újra a
  szolgáltatást. Ez megszakítana egy feltöltést

## Átköltözés régi kiszolgálóról

Ez átveszi egy kézzel indított kiszolgáló feladatlistáját és figyelt csatornáit:

```bash
sudo sh yt2aorg-bundle/get.sh --take-over /root/old-server/home
```

Azt a mappát adja meg, amelyben a `jobs.sqlite` van, vagy ennek a mentését: magát a `jobs.sqlite` fájlt, vagy egy `.tar`,
illetve `.tar.gz` fájlt, amelyben benne van. Az internetes parancsnál a `sh -s --` után ezt írja: `--service --take-over MAPPA`.

1. Állítsa le a régi kiszolgálót, amikor sem feltöltés, sem felvétel nem fut. Amíg egy program használja a feladatlistát, a
   telepítő nem veszi át.
2. Kapcsolja ki végleg, különben a géppel együtt újra elindul: `sudo systemctl disable --now NÉV`. A telepítő megnevezi azokat a
   szolgáltatásokat, amelyeket nem ő állított be. Nem nyúl hozzájuk.
3. Futtassa a fenti parancsot. A régi mappát csak olvassa.

**Amit az archive.org elutasított, az elutasítva marad.** Ez a régi verzió feltöltéseire is igaz, amely csak
sikertelenként jegyezte meg őket. Semmi sem küldi el újra őket, amíg Ön a `yt2aorg jobs retry` paranccsal nem dönt.

Nem veszi át: a kulcsokat, a webhelyek bejelentkezéseit, a beállításokat és a lemezen lévő videókat. Ha a régi
kiszolgálón olyan felvett anyag van, amely nincs az archive.orgon, a telepítő szól. Ne törölje a régi mappát, amíg ezt el nem
mentette.

Ha a szolgáltatásnak már vannak feladatai vagy csatornái, azok maradnak. Ilyenkor csak a megszakadt feltöltéseket és az
elutasításokat veszi át.

## Frissítés

Futtassa újra a telepítéskor használt parancsot egy újabb csomaggal. A telepítő

1. **megnézi, fut-e feltöltés vagy felvétel.** Ha igen, megmutatja, és megkérdezi: megvárja a végét, megszakítsa, vagy álljon
   meg. Terminál nélkül megáll, és semmit sem változtat, hacsak nem adja meg a `--wait` vagy az `--interrupt` kapcsolót. A
   `--wait` kapcsolóval magától folytatja.
2. **elmenti** a feladatlistát, a régi programot, a beállításokat és a szolgáltatás leírását a `/var/backups/yt2aorg` mappába. A
   feladatlista másolatát ellenőrzi. Jó másolat nélkül semmit sem cserél le. Az utolsó három mentés marad meg.
3. lecseréli a programot, és újraindítja a szolgáltatást.

A másik ablakban kézzel indított `yt2aorg archive` futását nem látja. Várja meg a végét.

## Visszatérés az előző verzióhoz

```bash
sudo yt2aorg-server --rollback
```

Visszateszi az utolsó mentésben lévő programot. Ha mindkét verzió ugyanazt a feladatlistát olvassa, a lista változatlan marad.

Ha nem, a régi verzió visszakapja a régi feladatlistáját, és **minden elvész, ami a frissítés óta történt**: az új feladatok
és csatornák, és az is, hogy az archive.org azóta mit utasított el. Ezeket a régi verzió újra elküldheti. A parancs erre
figyelmeztet, és csak akkor folytatja, ha beírja: `FORGET` (terminál nélkül: `--forget-newer-jobs`). A visszatérés előtti
állapotot is elmenti, így a második `--rollback` oda vezet vissza.

## Napló a fejlesztőknek

```bash
sudo yt2aorg-server --logs
```

Egyetlen fájlt készít az aktuális mappában: `yt2aorg-support-….tar.gz`. Benne van a szolgáltatás utolsó 14 napjának naplója, a
problémás feladatok üzenetei, a verziók, a szolgáltatás leírása, a beállítások, a feladatok száma, a lemez és a memória.

Mielőtt bármit kiírna:

- csak a fent felsorolt részeket csomagolja be. A kiszolgáló mappájából egyetlen fájlt sem másol
- eltávolítja a kulcsokat, tokeneket, jelszavakat, sütiket, bejelentkezéseket, e-mail- és IP-címeket,
  csevegésazonosítókat, hivatkozásokat, címeket, gyűjteményeket és neveket
- a kész fájlban megkeresi a kiszolgáló valódi kulcsait, tokenjeit, sütijeit és neveit. Ha egyet is talál, vagy ha egy
  kulcsfájl nem olvasható, **nem készül fájl**, és a parancs megmondja, miért

A fájlban lévő `README.txt` leírja, mi maradt ki. Az olyan címet, amelyet a kiszolgáló nem ismer, például egy webhely
üzenetében, nem tudja felismerni. Ezért nézzen bele a fájlba, mielőtt elküldi.

## Minden törlése

A szokásos eltávolítás megtartja az adatait, és megmondja, hol vannak. Ez azokat is törli:

```bash
sudo yt2aorg-server --remove-everything
```

Először megmutatja

- pontosan mit töröl: a szolgáltatást, a programot, a rendszerfelhasználót, a `/var/lib/yt2aorg` mappát a várólistával,
  kulcsokkal, bejelentkezésekkel és videókkal, a mentéseket és a `needrestart` fájlját
- mi marad: minden, amit nem a telepítő hozott létre, például más szolgáltatások, az `ffmpeg`, a másik lemezen lévő
  `work_dir`, a szimbolikus linkek és a saját fiókja fájljai
- **mi vész el**: a be nem fejezett feltöltések, az archive.orgon nem szereplő felvételek és a futó felvételek

Ezután felajánlja a fejlesztőknek szánt fájl elkészítését, és csak akkor töröl, ha beírja: `DELETE`. Szkriptben ezt
adja meg: `--yes-delete-everything`. A `--dry-run` kapcsolóval csak a listákat mutatja meg.

Sohasem követ olyan linket, amely kivezet a mappáiból. Ha a mappán belül másik lemez van csatolva, megáll, és semmit sem töröl.

A szolgáltatás régi sorai a rendszer naplójában maradnak, amíg az el nem dobja őket.

## Ha megáll

| Üzenet | Teendő |
|---|---|
| `stopped, so that nothing is cut off` | Feltöltés vagy felvétel fut. Semmi sem változott. Próbálja később, vagy adja meg a `--wait` kapcsolót |
| `the old server still uses …` | Állítsa le a régi kiszolgálót, amikor nem fut feltöltés, majd futtassa újra a parancsot |
| `the backup of the job list failed` | Semmit sem cserélt le. Szabadítson fel helyet, majd futtassa újra a parancsot |
| `does not match its SHA-256 checksum` | Másolja át újra a csomagot |
| `no file was made, so nothing private can get out` | A fölötte lévő sor megmondja, miért. A nem olvasható kulcsfájlnak a szolgáltatásé kell lennie: `sudo chown yt2aorg:yt2aorg FÁJL` |
| `programs of the user yt2aorg still run` | Semmit sem törölt, de a szolgáltatás ki van kapcsolva. Állítsa le ezeket, majd futtassa újra a parancsot |
| `another disk or folder is mounted at …` | Válassza le az `umount` paranccsal, majd futtassa újra |

Ezek egyike sem folytatódik magától.

## A telepítő nélkül

Ezt a munkát a program végzi, kézzel indított kiszolgálónál is: `yt2aorg server status`, `support`, `take-over`, `backup` és
`restore`. A `yt2aorg server --help` angolul elmagyarázza őket. A `status` 3-as kilépési kóddal jelzi, ha a leállítás most
megszakítana egy feltöltést vagy felvételt.
