-- SyncForever: in-game status for the SyncForever companion app.
-- Addons cannot reach the network or the disk, so the companion app does the
-- actual backup and leaves a note in this addon's saved variables.

local PREFIX = "|cff33bbffSyncForever|r: "
local STALE_DAYS = 3

local function Age(seconds)
    if seconds >= 86400 then
        local n = math.floor(seconds / 86400)
        return n .. (n == 1 and " day" or " days") .. " ago"
    elseif seconds >= 3600 then
        local n = math.floor(seconds / 3600)
        return n .. (n == 1 and " hour" or " hours") .. " ago"
    elseif seconds >= 60 then
        local n = math.floor(seconds / 60)
        return n .. (n == 1 and " minute" or " minutes") .. " ago"
    end
    return "just now"
end

local function Report(verbose)
    local db = SyncForeverDB
    if type(db) ~= "table" or type(db.lastSync) ~= "number" then
        print(PREFIX .. "no backup recorded yet. Close the game and run the SyncForever app to make one.")
        print(PREFIX .. "the app is a free download from github.com/hisXLNC/SyncForever")
        return
    end
    local elapsed = math.max(0, time() - db.lastSync)
    local when = " (" .. date("%Y-%m-%d %H:%M", db.lastSync) .. ")"
    -- The app records each restore: when, and which PC's backup from which time was put back.
    local restored = type(db.lastRestore) == "number" and db.lastRestore or nil
    local backupOf = ""
    if type(db.lastRestoreBackup) == "number" and db.lastRestoreBackup > 0 then
        backupOf = "'s backup of " .. date("%Y-%m-%d %H:%M", db.lastRestoreBackup)
    end
    if db.lastAction == "restore" then
        local from = db.lastRestoreFrom or db.lastPC
        print(PREFIX .. "settings restored " .. Age(elapsed) .. when .. " from " .. tostring(from) .. backupOf .. ".")
    else
        print(PREFIX .. "settings last backed up " .. Age(elapsed) .. when .. ".")
        if restored and (verbose or time() - restored < 7 * 86400) then
            print(PREFIX .. "last restore " .. Age(math.max(0, time() - restored)) .. " (" .. date("%Y-%m-%d %H:%M", restored) ..
                "), from " .. tostring(db.lastRestoreFrom) .. backupOf .. ".")
        end
    end
    if elapsed > STALE_DAYS * 86400 then
        print(PREFIX .. "|cffff5555that is a while ago.|r Start the game through the SyncForever app to back up automatically.")
    end
    if verbose then
        print(PREFIX .. "this PC is " .. tostring(db.thisPC) .. "; " .. tostring(db.snapshots or 0) .. " backups kept in the cloud.")
        print(PREFIX .. "changes you make now are backed up after you quit the game.")
    end
end

local frame = CreateFrame("Frame")
frame:RegisterEvent("PLAYER_LOGIN")
frame:SetScript("OnEvent", function()
    Report(false)
end)

SLASH_SYNCFOREVER1 = "/syncforever"
SLASH_SYNCFOREVER2 = "/syncf"
SlashCmdList["SYNCFOREVER"] = function()
    Report(true)
end
